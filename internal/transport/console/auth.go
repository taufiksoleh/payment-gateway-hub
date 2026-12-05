package console

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/totp"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// limited reports whether the client has made too many sign-in attempts.
func (h *Handler) limited(w http.ResponseWriter, r *http.Request, kind string) bool {
	if h.d.SignInLimiter == nil {
		return false
	}
	if h.d.SignInLimiter.Allow(kind + ":" + h.clientIP(r)).Allowed {
		return false
	}
	h.render(w, r, http.StatusTooManyRequests, "message.html", view{
		Title: "Too many attempts", Data: "Wait a minute before trying again.",
	})
	return true
}

func (h *Handler) loginPage(w http.ResponseWriter, r *http.Request) {
	if a, err := h.actor(r); err == nil {
		if a.Session.Verified {
			http.Redirect(w, r, "/console/", http.StatusSeeOther)
		} else {
			http.Redirect(w, r, "/console/2fa", http.StatusSeeOther)
		}
		return
	}
	h.render(w, r, http.StatusOK, "login.html", view{Title: "Sign in"})
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	if h.limited(w, r, "console-login") {
		return
	}
	email := r.PostFormValue("email")
	token, sess, err := h.d.Console.SignIn(r.Context(), email, r.PostFormValue("password"))
	if errors.Is(err, usecase.ErrSignIn) {
		h.render(w, r, http.StatusUnauthorized, "login.html", view{Title: "Sign in", Error: "Wrong email or password.", Data: email})
		return
	}
	if err != nil {
		h.fail(w, r, nil, err)
		return
	}
	h.setSession(w, token, sess.ExpiresAt)
	if !sess.Verified {
		http.Redirect(w, r, "/console/2fa", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/console/", http.StatusSeeOther)
}

func (h *Handler) twoFactorPage(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.render(w, r, http.StatusOK, "2fa.html", view{Title: "Two-factor sign-in", Actor: a})
}

func (h *Handler) twoFactor(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if h.limited(w, r, "console-2fa") {
		return
	}
	c, _ := r.Cookie(cookieName)
	err := h.d.Console.VerifyTwoFactor(r.Context(), c.Value, r.PostFormValue("code"))
	var verr *domain.ValidationError
	if errors.As(err, &verr) {
		h.render(w, r, http.StatusUnprocessableEntity, "2fa.html", view{Title: "Two-factor sign-in", Actor: a, Error: "That code is wrong or has expired."})
		return
	}
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	http.Redirect(w, r, "/console/", http.StatusSeeOther)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request, _ *usecase.Actor) {
	c, _ := r.Cookie(cookieName)
	_ = h.d.Console.SignOut(r.Context(), c.Value)
	h.clearSession(w)
	http.Redirect(w, r, "/console/login", http.StatusSeeOther)
}

type inviteData struct {
	Email    string
	Merchant string
	Role     domain.Role
}

func (h *Handler) invitePage(w http.ResponseWriter, r *http.Request) {
	inv, m, err := h.d.Console.FindInvite(r.Context(), r.PathValue("token"))
	if err != nil {
		h.render(w, r, http.StatusNotFound, "message.html", view{
			Title: "Invite not valid", Data: "The invite link was used, has expired or is wrong. Ask for a new one.",
		})
		return
	}
	h.render(w, r, http.StatusOK, "invite.html", view{Title: "Join " + m.Name, Data: inviteData{Email: inv.Email, Merchant: m.Name, Role: inv.Role}})
}

func (h *Handler) acceptInvite(w http.ResponseWriter, r *http.Request) {
	if h.limited(w, r, "console-login") {
		return
	}
	tokenParam := r.PathValue("token")
	inv, m, err := h.d.Console.FindInvite(r.Context(), tokenParam)
	if err != nil {
		h.render(w, r, http.StatusNotFound, "message.html", view{Title: "Invite not valid", Data: "The invite link was used, has expired or is wrong."})
		return
	}
	token, err := h.d.Console.AcceptInvite(r.Context(), tokenParam, strings.TrimSpace(r.PostFormValue("name")), r.PostFormValue("password"))
	var verr *domain.ValidationError
	if errors.As(err, &verr) {
		h.render(w, r, http.StatusUnprocessableEntity, "invite.html", view{
			Title: "Join " + m.Name, Error: verr.Error(), Data: inviteData{Email: inv.Email, Merchant: m.Name, Role: inv.Role},
		})
		return
	}
	if err != nil {
		h.fail(w, r, nil, err)
		return
	}
	h.setSession(w, token, time.Now().Add(usecase.SessionTTL))
	http.Redirect(w, r, "/console/", http.StatusSeeOther)
}

func (h *Handler) switchMerchant(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	c, _ := r.Cookie(cookieName)
	if err := h.d.Console.SwitchMerchant(r.Context(), c.Value, r.PostFormValue("merchant_id")); err != nil {
		h.fail(w, r, a, err)
		return
	}
	http.Redirect(w, r, "/console/", http.StatusSeeOther)
}

type profileData struct {
	TwoFactor bool
	Secret    string // a new secret being set up
	QR        any    // its QR code as a data URI
}

func (h *Handler) profile(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.renderProfile(w, r, a, http.StatusOK, "")
}

func (h *Handler) renderProfile(w http.ResponseWriter, r *http.Request, a *usecase.Actor, status int, msg string) {
	d := profileData{TwoFactor: a.User.TOTPSecret != ""}
	if !d.TwoFactor {
		secret, err := h.d.Console.NewTwoFactorSecret()
		if err != nil {
			h.fail(w, r, a, err)
			return
		}
		qr, err := qrDataURI(totp.URI("Payment Gateway Hub", a.User.Email, secret))
		if err != nil {
			h.fail(w, r, a, err)
			return
		}
		d.Secret, d.QR = secret, qr
	}
	h.render(w, r, status, "profile.html", view{Title: "Profile", Actor: a, Error: msg, Active: "profile", Data: d})
}

func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if r.PostFormValue("new_password") != r.PostFormValue("confirm_password") {
		h.renderProfile(w, r, a, http.StatusUnprocessableEntity, "The new passwords don't match.")
		return
	}
	err := h.d.Console.ChangePassword(r.Context(), a, r.PostFormValue("current_password"), r.PostFormValue("new_password"))
	var verr *domain.ValidationError
	if errors.As(err, &verr) {
		h.renderProfile(w, r, a, http.StatusUnprocessableEntity, verr.Error())
		return
	}
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	http.Redirect(w, r, "/console/profile?flash=password", http.StatusSeeOther)
}

func (h *Handler) enableTwoFactor(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	err := h.d.Console.EnableTwoFactor(r.Context(), a.User.ID, r.PostFormValue("secret"), r.PostFormValue("code"))
	var verr *domain.ValidationError
	if errors.As(err, &verr) {
		h.renderProfile(w, r, a, http.StatusUnprocessableEntity, verr.Error())
		return
	}
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	http.Redirect(w, r, "/console/profile?flash=2fa_on", http.StatusSeeOther)
}

func (h *Handler) disableTwoFactor(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if a.User.Operator {
		h.message(w, r, a, http.StatusConflict, "Can't turn it off", "Operators must keep two-factor sign-in on.")
		return
	}
	err := h.d.Console.DisableTwoFactor(r.Context(), a.User.ID, r.PostFormValue("code"))
	var verr *domain.ValidationError
	if errors.As(err, &verr) {
		h.renderProfile(w, r, a, http.StatusUnprocessableEntity, verr.Error())
		return
	}
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	http.Redirect(w, r, "/console/profile?flash=2fa_off", http.StatusSeeOther)
}
