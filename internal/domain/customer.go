package domain

import "strings"

// NormalizeEmail makes equal addresses compare equal.
func NormalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// NormalizePhone reduces an Indonesian phone number to digits with the 62
// country code, so "0812-3456-7890", "+62 812 3456 7890" and "6281234567890"
// compare equal.
func NormalizePhone(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	d := b.String()
	if strings.HasPrefix(d, "0") {
		d = "62" + d[1:]
	}
	return d
}

// Matches reports whether a payment's customer has this email or phone.
func (c Customer) Matches(email, phone string) bool {
	return (email != "" && NormalizeEmail(c.Email) == NormalizeEmail(email)) ||
		(phone != "" && NormalizePhone(c.Phone) == NormalizePhone(phone))
}
