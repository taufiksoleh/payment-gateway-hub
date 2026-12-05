package domain

import "time"

// ConsoleUser is a person who signs in to the web console. Programs use API
// keys instead.
type ConsoleUser struct {
	ID           string
	Email        string // normalized, unique
	Name         string
	PasswordHash string
	TOTPSecret   string // empty until two-factor sign-in is enabled
	Operator     bool   // runs the hub: sees every merchant and system health
	CreatedAt    time.Time
}

// Role is what a user may do for one merchant.
type Role string

const (
	RoleOwner     Role = "owner"     // everything, including team, gateways and API keys
	RoleDeveloper Role = "developer" // gateways, API keys, webhooks, routing, settings
	RoleFinance   Role = "finance"   // payments, refunds, reconciliation, fees, exports
	RoleViewer    Role = "viewer"    // read-only, customer details masked
)

func (r Role) Valid() bool {
	switch r {
	case RoleOwner, RoleDeveloper, RoleFinance, RoleViewer:
		return true
	}
	return false
}

// Permission is one kind of console action.
type Permission string

const (
	PermView          Permission = "view"
	PermViewCustomers Permission = "view_customers" // unmasked customer details
	PermRefund        Permission = "refund"         // refunds, syncs, charges
	PermFinance       Permission = "finance"        // reconciliation, fees, links, exports
	PermDevelop       Permission = "develop"        // gateways, keys, webhooks, routing, settings
	PermTeam          Permission = "team"           // members and invites
	PermCompliance    Permission = "compliance"     // customer export and erasure
)

var rolePermissions = map[Role][]Permission{
	RoleOwner:     {PermView, PermViewCustomers, PermRefund, PermFinance, PermDevelop, PermTeam, PermCompliance},
	RoleDeveloper: {PermView, PermViewCustomers, PermDevelop},
	RoleFinance:   {PermView, PermViewCustomers, PermRefund, PermFinance},
	RoleViewer:    {PermView},
}

// Can reports whether the role grants p.
func (r Role) Can(p Permission) bool {
	for _, x := range rolePermissions[r] {
		if x == p {
			return true
		}
	}
	return false
}

// Membership gives a user a role at a merchant.
type Membership struct {
	UserID     string
	MerchantID string
	Role       Role
	CreatedAt  time.Time
}

// Session is a signed-in browser. TokenHash is the SHA-256 of the cookie
// value, so a database leak doesn't hand out sessions.
type Session struct {
	TokenHash  string
	UserID     string
	MerchantID string // the merchant being worked on; empty for operators on system pages
	CSRF       string // must accompany every form post
	Verified   bool   // false until the two-factor code is entered
	ExpiresAt  time.Time
	CreatedAt  time.Time
}

// Invite lets someone join a merchant's team with a role. TokenHash is the
// SHA-256 of the link's token.
type Invite struct {
	TokenHash  string
	MerchantID string
	Email      string
	Role       Role
	InvitedBy  string
	ExpiresAt  time.Time
	AcceptedAt *time.Time
	CreatedAt  time.Time
}
