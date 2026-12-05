package httpapi

import (
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"rsc.io/qr"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// Customer-facing pages: the checkout behind payment links, and each
// payment's status page. They are in Indonesian, for Indonesian shoppers.

//go:embed pages/*.html
var pageFiles embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"rupiah":      rupiah,
	"wib":         func(t any) string { return formatWIB(t) },
	"channelName": channelName,
	"statusName":  statusName,
}).ParseFS(pageFiles, "pages/*.html"))

// pageHeaders lock pages down: no scripts at all, no framing, and no
// Referer that would leak the status token.
func pageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' https: data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
}

func renderPage(w http.ResponseWriter, status int, name string, data any) {
	pageHeaders(w)
	w.WriteHeader(status)
	_ = pages.ExecuteTemplate(w, name, data)
}

type messagePage struct {
	Title, Message string
	Refresh        bool
	Brand          brand
}

func renderMessage(w http.ResponseWriter, status int, title, message string) {
	renderPage(w, status, "message.html", messagePage{Title: title, Message: message})
}

type checkoutForm struct {
	Channel, Amount, Name, Email, Phone string
}

// brand is a merchant's checkout branding, already validated.
type brand struct {
	Accent template.CSS // a #rrggbb colour, or empty
	Logo   string
}

func newBrand(color, logo string) brand {
	if domain.ValidateBranding(color, logo) != nil {
		return brand{}
	}
	return brand{Accent: template.CSS(color), Logo: logo} //nolint:gosec // validated as #rrggbb
}

type checkoutPage struct {
	*usecase.Checkout
	Brand                brand
	Title                string
	Refresh              bool
	Error                string
	Form                 checkoutForm
	MinAmount, MaxAmount int64
}

// GET /pay/{id}
func (h *handlers) checkoutPage(w http.ResponseWriter, r *http.Request) {
	c, ok := h.loadCheckout(w, r)
	if !ok {
		return
	}
	if c.Pending != nil {
		http.Redirect(w, r, "/status/"+c.Pending.StatusToken, http.StatusSeeOther)
		return
	}
	renderPage(w, http.StatusOK, "checkout.html", checkoutPage{
		Checkout: c, Brand: newBrand(c.BrandColor, c.LogoURL), Title: c.Link.Description,
		MinAmount: domain.MinOpenAmount, MaxAmount: domain.MaxOpenAmount,
	})
}

// POST /pay/{id}
func (h *handlers) submitCheckout(w http.ResponseWriter, r *http.Request) {
	c, ok := h.loadCheckout(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		renderMessage(w, http.StatusBadRequest, "Formulir tidak valid", "Muat ulang halaman dan coba lagi.")
		return
	}
	form := checkoutForm{
		Channel: r.PostForm.Get("channel"), Amount: r.PostForm.Get("amount"),
		Name: strings.TrimSpace(r.PostForm.Get("name")), Email: strings.TrimSpace(r.PostForm.Get("email")),
		Phone: strings.TrimSpace(r.PostForm.Get("phone")),
	}
	method, channel, _ := strings.Cut(form.Channel, ":")
	amount, _ := strconv.ParseInt(form.Amount, 10, 64)

	p, err := h.links.Pay(r.Context(), c.Link.ID, usecase.PayInput{
		Method: domain.Method(method), Channel: domain.Channel(channel), Amount: amount,
		Customer: domain.Customer{Name: form.Name, Email: form.Email, Phone: form.Phone},
	})
	var verr *domain.ValidationError
	switch {
	case err == nil:
		http.Redirect(w, r, "/status/"+p.StatusToken, http.StatusSeeOther)
	case errors.As(err, &verr), errors.Is(err, domain.ErrInvalidInput):
		recordError(r.Context(), err, nil)
		renderPage(w, http.StatusUnprocessableEntity, "checkout.html", checkoutPage{
			Checkout: c, Brand: newBrand(c.BrandColor, c.LogoURL), Title: c.Link.Description, Error: customerError(err), Form: form,
			MinAmount: domain.MinOpenAmount, MaxAmount: domain.MaxOpenAmount,
		})
	case errors.Is(err, domain.ErrInvalidTransition):
		recordError(r.Context(), err, nil)
		renderMessage(w, http.StatusConflict, "Link tidak aktif", "Link pembayaran ini sudah tidak bisa dipakai.")
	default:
		recordError(r.Context(), err, nil)
		renderMessage(w, http.StatusBadGateway, "Pembayaran belum bisa dibuat",
			"Penyedia pembayaran sedang bermasalah. Coba lagi beberapa saat lagi atau pilih metode lain.")
	}
}

// loadCheckout renders the error page itself when the link can't be used.
func (h *handlers) loadCheckout(w http.ResponseWriter, r *http.Request) (*usecase.Checkout, bool) {
	c, err := h.links.Checkout(r.Context(), r.PathValue("id"))
	if errors.Is(err, domain.ErrNotFound) {
		renderMessage(w, http.StatusNotFound, "Link tidak ditemukan", "Periksa kembali link pembayaran dari penjual.")
		return nil, false
	}
	if err != nil {
		recordError(r.Context(), err, nil)
		renderMessage(w, http.StatusInternalServerError, "Terjadi kesalahan", "Coba lagi beberapa saat lagi.")
		return nil, false
	}
	switch c.Status {
	case domain.LinkCompleted:
		renderMessage(w, http.StatusGone, "Sudah dibayar", "Link pembayaran ini sudah lunas. Terima kasih!")
		return nil, false
	case domain.LinkExpired, domain.LinkDeactivated:
		renderMessage(w, http.StatusGone, "Link tidak aktif", "Link pembayaran ini sudah tidak berlaku. Hubungi penjual untuk link baru.")
		return nil, false
	}
	return c, true
}

// customerError turns a validation error into a sentence for shoppers.
func customerError(err error) string {
	var verr *domain.ValidationError
	if errors.As(err, &verr) {
		switch verr.Field {
		case "amount":
			return fmt.Sprintf("Jumlah harus antara %s dan %s.", rupiah(domain.MinOpenAmount), rupiah(domain.MaxOpenAmount))
		case "channel":
			return "Pilih salah satu metode pembayaran."
		case "customer.phone":
			return "Nomor HP wajib diisi untuk metode ini."
		}
	}
	return "Periksa kembali isian Anda."
}

type statusPage struct {
	Brand        brand
	P            *domain.Payment
	Token        string
	MerchantName string
	Channel      domain.PaymentChannel
	Title        string
	Refresh      bool
}

// GET /status/{token}
func (h *handlers) paymentStatusPage(w http.ResponseWriter, r *http.Request) {
	p, ok := h.loadByToken(w, r)
	if !ok {
		return
	}
	var (
		name string
		b    brand
	)
	if m, err := h.merchants.Merchant(r.Context(), p.MerchantID); err == nil {
		name, b = m.Name, newBrand(m.BrandColor, m.LogoURL)
	}
	renderPage(w, http.StatusOK, "status.html", statusPage{
		Brand: b, P: p, Token: r.PathValue("token"), MerchantName: name, Title: "Status pembayaran",
		Channel: domain.PaymentChannel{Method: p.Method, Channel: p.Channel}, Refresh: p.Status == domain.StatusPending,
	})
}

// GET /status/{token}/qr.png renders the QRIS payload as an image.
func (h *handlers) paymentQR(w http.ResponseWriter, r *http.Request) {
	p, ok := h.loadByToken(w, r)
	if !ok {
		return
	}
	if p.Action.QRString == "" {
		http.NotFound(w, r)
		return
	}
	code, err := qr.Encode(p.Action.QRString, qr.M)
	if err != nil {
		writeError(w, r, err)
		return
	}
	code.Scale = 8
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(code.PNG())
}

func (h *handlers) loadByToken(w http.ResponseWriter, r *http.Request) (*domain.Payment, bool) {
	p, err := h.payments.ByStatusToken(r.Context(), r.PathValue("token"))
	if errors.Is(err, domain.ErrNotFound) {
		renderMessage(w, http.StatusNotFound, "Pembayaran tidak ditemukan", "Periksa kembali link dari penjual.")
		return nil, false
	}
	if err != nil {
		recordError(r.Context(), err, nil)
		renderMessage(w, http.StatusInternalServerError, "Terjadi kesalahan", "Coba lagi beberapa saat lagi.")
		return nil, false
	}
	return p, true
}

// rupiah formats 1250000 as "Rp1.250.000".
func rupiah(v int64) string {
	s := strconv.FormatInt(v, 10)
	var b strings.Builder
	for i, d := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(d)
	}
	return "Rp" + b.String()
}

var wibZone = time.FixedZone("WIB", 7*60*60)

func formatWIB(v any) string {
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x
	case *time.Time:
		if x == nil {
			return ""
		}
		t = *x
	}
	return t.In(wibZone).Format("2 Jan 2006, 15.04") + " WIB"
}

var channelNames = map[domain.Channel]string{
	domain.ChannelBCA: "BCA", domain.ChannelBNI: "BNI", domain.ChannelBRI: "BRI", domain.ChannelMandiri: "Mandiri",
	domain.ChannelPermata: "Permata", domain.ChannelCIMB: "CIMB Niaga", domain.ChannelBSI: "BSI",
	domain.ChannelQRIS: "QRIS", domain.ChannelGoPay: "GoPay", domain.ChannelOVO: "OVO", domain.ChannelDANA: "DANA",
	domain.ChannelShopeePay: "ShopeePay", domain.ChannelLinkAja: "LinkAja",
	domain.ChannelAlfamart: "Alfamart", domain.ChannelIndomaret: "Indomaret", domain.ChannelCard: "Kartu kredit/debit",
}

func channelName(c domain.PaymentChannel) string {
	name, ok := channelNames[c.Channel]
	if !ok {
		name = string(c.Channel)
	}
	if c.Method == domain.MethodVirtualAccount {
		return "Virtual account " + name
	}
	return name
}

var statusNames = map[domain.Status]string{
	domain.StatusPending: "Menunggu pembayaran", domain.StatusPaid: "Lunas", domain.StatusFailed: "Gagal",
	domain.StatusExpired: "Kedaluwarsa", domain.StatusCancelled: "Dibatalkan",
	domain.StatusPartiallyRefunded: "Lunas, sebagian dikembalikan", domain.StatusRefunded: "Dana dikembalikan",
}

func statusName(s domain.Status) string { return statusNames[s] }
