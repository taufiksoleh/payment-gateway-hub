package httpapi

import (
	"net/http"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type createOperatorRequest struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

type consoleUserResponse struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	Operator  bool      `json:"operator"`
	CreatedAt time.Time `json:"created_at"`
}

// POST /v1/operators creates a web console operator: the first one is how
// the console is bootstrapped.
func (h *handlers) createOperator(w http.ResponseWriter, r *http.Request) {
	var req createOperatorRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	u, err := h.consoleUsers.CreateUser(r.Context(), req.Email, req.Name, req.Password, true)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, consoleUserResponse{ID: u.ID, Email: u.Email, Name: u.Name, Operator: u.Operator, CreatedAt: u.CreatedAt})
}

type consoleInviteRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

type consoleInviteResponse struct {
	URL string `json:"url"`
}

// POST /v1/merchants/{id}/console-invites returns a link that adds someone
// to the merchant's console team.
func (h *handlers) createConsoleInvite(w http.ResponseWriter, r *http.Request) {
	var req consoleInviteRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	role := domain.Role(req.Role)
	if role == "" {
		role = domain.RoleOwner
	}
	token, err := h.consoleUsers.InviteTo(r.Context(), r.PathValue("id"), "", req.Email, role)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, consoleInviteResponse{URL: h.publicURL + "/console/invite/" + token})
}
