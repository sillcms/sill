package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

const (
	// maxRoles counts the built-in roles too, so one page holds the whole list.
	maxRoles                = 100
	maxRoleLabelRunes       = 60
	maxRoleDescriptionRunes = 300
	maxRoleKeyLen           = 50
)

var (
	ErrRoleNotFound   = db.NotFound("role not found")
	ErrRoleBuiltIn    = db.Conflict("the built-in roles cannot be changed or deleted; copy one instead")
	ErrRoleLabelTaken = db.Conflict("a role with this name already exists")
	// ErrRoleStale refuses a save made against a role that changed after it was read.
	ErrRoleStale = db.Conflict("the role changed since it was read; reload it and save again")
	// ErrRoleInUse matches every refusal to delete a role that something names.
	ErrRoleInUse = db.Conflict("the role is in use")
)

type roleInUseError struct{ msg string }

func (e roleInUseError) Error() string { return e.msg }
func (e roleInUseError) Unwrap() error { return ErrRoleInUse }

// RoleCapability is a capability that a custom role may hold.
type RoleCapability struct {
	Capability Capability `json:"capability"`
	// Requires lists what a role must hold as well for this one to be of use.
	Requires []Capability `json:"requires"`
	// Always marks what every custom role holds, whoever saves it.
	Always bool `json:"always"`
}

// customRoleCapabilities is all that a custom role can hold. A capability that
// is missing here is for the administrator role only: a save that names it is
// refused, and one that got into a stored role in another way counts for nothing.
var customRoleCapabilities = []RoleCapability{
	{Capability: CapEntriesRead, Always: true},
	{Capability: CapEntriesCreate, Requires: []Capability{CapEntriesEditOwn}},
	{Capability: CapEntriesEditOwn},
	{Capability: CapEntriesPublishOwn, Requires: []Capability{CapEntriesEditOwn}},
	{Capability: CapEntriesDeleteOwn, Requires: []Capability{CapEntriesEditOwn}},
	{Capability: CapEntriesEditAny, Requires: []Capability{CapEntriesEditOwn}},
	{Capability: CapEntriesPublishAny, Requires: []Capability{CapEntriesPublishOwn, CapEntriesEditAny}},
	{Capability: CapEntriesDeleteAny, Requires: []Capability{CapEntriesDeleteOwn, CapEntriesEditAny}},
	{Capability: CapMediaUpload},
	{Capability: CapMediaManageAny, Requires: []Capability{CapMediaUpload}},
	{Capability: CapMenusManage},
	{Capability: CapTermsManage},
	{Capability: CapRedirectsManage},
	{Capability: CapIntegrationsRead},
	{Capability: CapDeploysRun},
	{Capability: CapCachePurgePaths},
	{Capability: CapCommentsModerate},
	{Capability: CapTokensManageOwn, Always: true},
	{Capability: CapPreferencesManageOwn, Always: true},
}

// CustomRoleCapabilities lists what a custom role may hold, in the order to show it.
func CustomRoleCapabilities() []RoleCapability {
	list := slices.Clone(customRoleCapabilities)
	for i := range list {
		list[i].Requires = append([]Capability{}, list[i].Requires...)
	}
	return list
}

func customRoleCapability(c Capability) (RoleCapability, bool) {
	i := slices.IndexFunc(customRoleCapabilities, func(rc RoleCapability) bool { return rc.Capability == c })
	if i < 0 {
		return RoleCapability{}, false
	}
	return customRoleCapabilities[i], true
}

// roleGrant is a role with the capabilities it has now. custom is nil for a
// built-in role, whose capabilities are in RoleCapabilities, and for a role that
// was not read with them.
type roleGrant struct {
	role   Role
	custom map[Capability]bool
}

// has reports whether the role holds c. A custom role whose capabilities were
// not loaded holds nothing, and says so in the log: the code that built it did
// not read RoleColumn.
func (g roleGrant) has(c Capability) bool {
	if held, ok := RoleCapabilities[g.role]; ok {
		return held[c]
	}
	if g.custom == nil && g.role != "" {
		slog.Error("a role was used without its capabilities, so it allows nothing",
			"event", "auth.role_not_loaded", "role", string(g.role), "capability", string(c))
	}
	return g.custom[c]
}

// canPublish reports whether the role can publish at least its own entries.
func (g roleGrant) canPublish() bool { return g.has(CapEntriesPublishOwn) }

// within reports whether other holds everything that g does.
func (g roleGrant) within(other roleGrant) bool {
	for c := range RoleCapabilities[RoleAdministrator] {
		if g.has(c) && !other.has(c) {
			return false
		}
	}
	return true
}

func (u *User) grant() roleGrant { return roleGrant{role: u.Role, custom: u.custom} }

// RoleColumn is what a query selects to load a user's role. role is the SQL
// name of the column that holds it, such as "u.role". It gives the role and its
// capabilities as one value, for User.ScanRole, so that a query cannot read one
// without the other.
func RoleColumn(role string) string {
	return `(SELECT ` + roleValue + ` FROM roles held WHERE held.key = ` + role + `)`
}

const roleValue = `json_build_object('role', held.key, 'capabilities', held.capabilities)`

// roleScanner sets the role of u from a RoleColumn. NULL leaves u without a role.
type roleScanner struct{ u *User }

// ScanRole is the scan target for a RoleColumn.
func (u *User) ScanRole() any { return roleScanner{u} }

func (s roleScanner) Scan(src any) error {
	var text []byte
	switch v := src.(type) {
	case nil:
		s.u.Role, s.u.custom = "", nil
		return nil
	case string:
		text = []byte(v)
	case []byte:
		text = v
	default:
		return fmt.Errorf("scan role from %T", src)
	}
	var row struct {
		Role         Role         `json:"role"`
		Capabilities []Capability `json:"capabilities"`
	}
	if err := json.Unmarshal(text, &row); err != nil {
		return fmt.Errorf("scan role: %w", err)
	}
	s.u.Role, s.u.custom = row.Role, nil
	if row.Role.BuiltIn() {
		return nil
	}
	s.u.custom = make(map[Capability]bool, len(row.Capabilities))
	for _, c := range row.Capabilities {
		if _, ok := customRoleCapability(c); ok {
			s.u.custom[c] = true
		}
	}
	return nil
}

// holdRole returns role as it is now and keeps it from being changed or deleted
// until tx ends. It is a ValidationError on field when there is no such role.
// Roles come last in the order that db.InTx gives.
func holdRole(ctx context.Context, tx pgx.Tx, role Role, field string) (roleGrant, error) {
	var u User
	err := tx.QueryRow(ctx, `SELECT `+roleValue+` FROM roles held WHERE held.key = $1 FOR SHARE`, string(role)).Scan(u.ScanRole())
	if errors.Is(err, pgx.ErrNoRows) {
		return roleGrant{}, ValidationError{Msg: "there is no such role", Field: field}
	}
	return u.grant(), err
}

// RoleDetails is a role as administrators see it.
type RoleDetails struct {
	Key          Role         `json:"key"`
	Label        string       `json:"label"`
	Description  string       `json:"description"`
	BuiltIn      bool         `json:"built_in"`
	Capabilities []Capability `json:"capabilities"`
	// People counts every account with the role, deactivated ones included.
	People int64 `json:"people"`
	// OpenInvites counts the invitations with the role that were neither used
	// nor revoked. An expired one is open: it can be sent again.
	OpenInvites int64     `json:"open_invites"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// RoleInput is a custom role as an administrator saves it.
type RoleInput struct {
	Label        string       `json:"label"`
	Description  string       `json:"description"`
	Capabilities []Capability `json:"capabilities"`
	// UpdatedAt is the updated_at the caller read. When it is set, UpdateRole
	// fails with ErrRoleStale if the role changed since.
	UpdatedAt *time.Time `json:"updated_at"`
}

// roleOrder puts the built-in roles first, from the most to the least capable,
// and the others by name.
const roleOrder = `array_position(ARRAY['administrator', 'editor', 'author', 'contributor'], r.key), lower(r.label), r.key`

const roleDetailCols = `r.key, r.label, r.description, ` + `(SELECT ` + roleValue + ` FROM roles held WHERE held.key = r.key), r.updated_at,
	(SELECT count(*) FROM users u WHERE u.role = r.key),
	(SELECT count(*) FROM user_invites i WHERE i.role = r.key AND i.used_at IS NULL AND i.revoked_at IS NULL)`

func scanRoleDetails(row pgx.Row) (RoleDetails, error) {
	var d RoleDetails
	var u User
	err := row.Scan(&d.Key, &d.Label, &d.Description, u.ScanRole(), &d.UpdatedAt, &d.People, &d.OpenInvites)
	if errors.Is(err, pgx.ErrNoRows) {
		return RoleDetails{}, ErrRoleNotFound
	}
	d.BuiltIn = d.Key.BuiltIn()
	d.Capabilities = u.EffectiveCapabilities()
	return d, err
}

func roleDetails(ctx context.Context, q rowQuerier, key Role) (RoleDetails, error) {
	return scanRoleDetails(q.QueryRow(ctx, `SELECT `+roleDetailCols+` FROM roles r WHERE r.key = $1`, string(key)))
}

// ListRoles returns every role, the built-in ones first. There are at most
// maxRoles.
func (s *Store) ListRoles(ctx context.Context) ([]RoleDetails, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+roleDetailCols+` FROM roles r ORDER BY `+roleOrder)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (RoleDetails, error) { return scanRoleDetails(row) })
}

// GetRole returns one role, or ErrRoleNotFound.
func (s *Store) GetRole(ctx context.Context, key Role) (RoleDetails, error) {
	return roleDetails(ctx, s.pool, key)
}

// clean trims the texts and returns the input with the capabilities sorted, each
// one once, and with those that every custom role holds.
func (in RoleInput) clean() (RoleInput, error) {
	in.Label, in.Description = strings.TrimSpace(in.Label), strings.TrimSpace(in.Description)
	switch {
	case in.Label == "" || utf8.RuneCountInString(in.Label) > maxRoleLabelRunes:
		return in, ValidationError{Msg: fmt.Sprintf("label is required (at most %d characters)", maxRoleLabelRunes), Field: "label"}
	case !utf8.ValidString(in.Label) || strings.ContainsFunc(in.Label, unicode.IsControl):
		return in, ValidationError{Msg: "label must be one line of text", Field: "label"}
	case utf8.RuneCountInString(in.Description) > maxRoleDescriptionRunes:
		return in, ValidationError{Msg: fmt.Sprintf("description must be at most %d characters", maxRoleDescriptionRunes), Field: "description"}
	case !utf8.ValidString(in.Description) || strings.ContainsRune(in.Description, 0):
		return in, ValidationError{Msg: "description must be valid text", Field: "description"}
	case in.Capabilities == nil:
		return in, ValidationError{Msg: "capabilities is required", Field: "capabilities"}
	}
	held := map[Capability]bool{}
	for _, rc := range customRoleCapabilities {
		if rc.Always {
			held[rc.Capability] = true
		}
	}
	for _, c := range in.Capabilities {
		if _, ok := customRoleCapability(c); !ok {
			if RoleCapabilities[RoleAdministrator][c] {
				return in, ValidationError{Msg: string(c) + " is for administrators only; a custom role cannot have it", Field: "capabilities"}
			}
			return in, ValidationError{Msg: "capabilities must be known capabilities", Field: "capabilities"}
		}
		held[c] = true
	}
	in.Capabilities = make([]Capability, 0, len(held))
	for _, rc := range customRoleCapabilities {
		if !held[rc.Capability] {
			continue
		}
		for _, needed := range rc.Requires {
			if !held[needed] {
				return in, ValidationError{Msg: string(rc.Capability) + " needs " + string(needed) + " as well", Field: "capabilities"}
			}
		}
		in.Capabilities = append(in.Capabilities, rc.Capability)
	}
	slices.Sort(in.Capabilities)
	return in, nil
}

// checkGrants refuses to add a capability to a role that by does not have
// themselves, so a token cannot give people more than its own scopes. before is
// what the role holds already.
func checkGrants(by *User, before, after []Capability) error {
	for _, c := range after {
		if rc, _ := customRoleCapability(c); !rc.Always && !slices.Contains(before, c) && !by.Has(c) {
			return MissingCapabilityError{Capability: c}
		}
	}
	return nil
}

var notInRoleKey = regexp.MustCompile(`[^a-z0-9]+`)

// newRoleKey makes a key from label that is not in taken. text is the label
// without accents.
func newRoleKey(text string, taken []string) string {
	base := strings.Trim(notInRoleKey.ReplaceAllString(strings.ToLower(text), "-"), "-")
	if len(base) > maxRoleKeyLen {
		base = strings.TrimRight(base[:maxRoleKeyLen], "-")
	}
	if base == "" {
		base = "role"
	}
	key := base
	for n := 2; slices.Contains(taken, key); n++ {
		key = base + "-" + strconv.Itoa(n)
	}
	return key
}

// CreateRole adds a custom role on behalf of by. A copyOf that names a role
// gives the description and the capabilities that in leaves out, except those
// that no custom role may hold. A role with such capabilities gives no
// description, since that speaks of them. It returns ErrRoleLabelTaken for a name in use
// and MissingCapabilityError for a capability that by does not have.
func (s *Store) CreateRole(ctx context.Context, by *User, in RoleInput, copyOf Role) (RoleDetails, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (RoleDetails, error) {
		if copyOf != "" {
			from, err := roleDetails(ctx, tx, copyOf)
			if errors.Is(err, ErrRoleNotFound) {
				return RoleDetails{}, ValidationError{Msg: "copy_of must be the key of a role", Field: "copy_of"}
			}
			if err != nil {
				return RoleDetails{}, err
			}
			allowed := slices.DeleteFunc(slices.Clone(from.Capabilities), func(c Capability) bool {
				_, ok := customRoleCapability(c)
				return !ok
			})
			if in.Capabilities == nil {
				in.Capabilities = allowed
			}
			// Otherwise the description names what the copy cannot do.
			if strings.TrimSpace(in.Description) == "" && len(allowed) == len(from.Capabilities) {
				in.Description = from.Description
			}
		}
		in, err := in.clean()
		if err != nil {
			return RoleDetails{}, err
		}
		if err := checkGrants(by, nil, in.Capabilities); err != nil {
			return RoleDetails{}, err
		}
		// One at a time, or two could pass the limit or choose the same key.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('roles'))`); err != nil {
			return RoleDetails{}, err
		}
		var taken []string
		var text string
		if err := tx.QueryRow(ctx, `SELECT (SELECT array_agg(key) FROM roles),
			regexp_replace(normalize($1, NFKD), '[\u0300-\u036f]', '', 'g')`, in.Label).Scan(&taken, &text); err != nil {
			return RoleDetails{}, err
		}
		if len(taken) >= maxRoles {
			return RoleDetails{}, ValidationError{Msg: fmt.Sprintf("a site has at most %d roles; delete one first", maxRoles)}
		}
		key := newRoleKey(text, taken)
		if _, err := tx.Exec(ctx, `INSERT INTO roles (key, label, description, capabilities) VALUES ($1, $2, $3, $4)`,
			key, in.Label, in.Description, in.Capabilities); err != nil {
			return RoleDetails{}, mapRoleErr(err)
		}
		return roleDetails(ctx, tx, Role(key))
	})
}

// roleMembersLockKey is the advisory lock on who has which role. UpdateRole
// holds it while a role loses a capability, and updateUserTx shares it, so that
// no account changes to or from the role between the reading of its people and
// the commit. A new account needs no lock: it has no schedules or app grants.
// It is taken before any row lock.
const roleMembersLockKey = `hashtextextended('role_members', 0)`

func mapRoleErr(err error) error {
	if db.Constraint(err) == "roles_label_key" {
		return ErrRoleLabelTaken
	}
	return err
}

// UpdateRole replaces the name, description and capabilities of a custom role
// on behalf of by. The people who have it hold the new capabilities from their
// next request. When the role loses a capability, their app grants end, and when
// it loses publishing, what they scheduled stops, as for one person in
// UpdateUser. It returns ErrRoleNotFound, ErrRoleBuiltIn, ErrRoleStale,
// ErrRoleLabelTaken, or MissingCapabilityError for a new capability that by does
// not have.
func (s *Store) UpdateRole(ctx context.Context, by *User, key Role, in RoleInput) (RoleDetails, error) {
	if key.BuiltIn() {
		return RoleDetails{}, ErrRoleBuiltIn
	}
	in, err := in.clean()
	if err != nil {
		return RoleDetails{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (RoleDetails, error) {
		before, err := roleDetails(ctx, tx, key)
		if err != nil {
			return RoleDetails{}, err
		}
		if in.UpdatedAt != nil && !in.UpdatedAt.Equal(before.UpdatedAt) {
			return RoleDetails{}, ErrRoleStale
		}
		if err := checkGrants(by, before.Capabilities, in.Capabilities); err != nil {
			return RoleDetails{}, err
		}
		was := User{Role: key, custom: capabilitySet(before.Capabilities...)}
		now := User{Role: key, custom: capabilitySet(in.Capabilities...)}
		var work scheduledWork
		var people []uuid.UUID
		if !was.grant().within(now.grant()) {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+roleMembersLockKey+`)`); err != nil {
				return RoleDetails{}, err
			}
			list := func(sql string) ([]uuid.UUID, error) {
				rows, err := tx.Query(ctx, sql, string(key))
				if err != nil {
					return nil, err
				}
				return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			}
			// The work and then the people, before the role, in the order that db.InTx gives.
			if losesPublishing(&was, &now) {
				publishers, err := list(`SELECT id FROM users WHERE role = $1 AND can_publish AND deactivated_at IS NULL`)
				if err != nil {
					return RoleDetails{}, err
				}
				if work, err = lockScheduledWorkTx(ctx, tx, publishers, false); err != nil {
					return RoleDetails{}, err
				}
			}
			// Waits for an app grant that is being issued, as lockUserTx does.
			if people, err = list(`SELECT id FROM users WHERE role = $1 ORDER BY id FOR NO KEY UPDATE`); err != nil {
				return RoleDetails{}, err
			}
		}
		// Matching the version that was read makes this the check for a stale save
		// too, and the capabilities compared above the ones it replaces.
		tag, err := tx.Exec(ctx, `UPDATE roles SET label = $2, description = $3, capabilities = $4,
				updated_at = GREATEST(now(), updated_at + interval '1 microsecond')
			WHERE key = $1 AND updated_at = $5`, string(key), in.Label, in.Description, in.Capabilities, before.UpdatedAt)
		if err != nil {
			return RoleDetails{}, mapRoleErr(err)
		}
		if tag.RowsAffected() == 0 {
			return RoleDetails{}, ErrRoleStale
		}
		if err := work.stopTx(ctx, tx, &was, &now); err != nil {
			return RoleDetails{}, err
		}
		if err := endAppGrantsTx(ctx, tx, people); err != nil {
			return RoleDetails{}, err
		}
		return roleDetails(ctx, tx, key)
	})
}

// DeleteRole removes a custom role that nobody has. It is a conflict for a
// built-in role (ErrRoleBuiltIn) and while a person, an open invitation or
// single sign-on uses the role (ErrRoleInUse). When updatedAt is set, it is
// ErrRoleStale if the role changed since.
func (s *Store) DeleteRole(ctx context.Context, key Role, updatedAt *time.Time) (RoleDetails, error) {
	if key.BuiltIn() {
		return RoleDetails{}, ErrRoleBuiltIn
	}
	var deleted RoleDetails
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Whoever gives somebody the role holds this row until they commit, or
		// waits here and then finds no such role.
		tag, err := tx.Exec(ctx, `SELECT 1 FROM roles WHERE key = $1 FOR UPDATE`, string(key))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrRoleNotFound
		}
		d, err := roleDetails(ctx, tx, key)
		if err != nil {
			return err
		}
		if updatedAt != nil && !updatedAt.Equal(d.UpdatedAt) {
			return ErrRoleStale
		}
		if d.People+d.OpenInvites > 0 {
			return roleInUseError{fmt.Sprintf("people or invitations still have this role (people: %d, open invitations: %d); give them another one first", d.People, d.OpenInvites)}
		}
		var ssoDefault bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM oidc_policy WHERE default_role = $1)`, string(key)).Scan(&ssoDefault); err != nil {
			return err
		}
		if ssoDefault {
			return roleInUseError{"single sign-on gives this role to new people; choose another role there first"}
		}
		// A new role with the same key must not find itself on the list.
		if _, err := tx.Exec(ctx, `UPDATE two_factor_policy
			SET required_roles = array_remove(required_roles, $1), required_since = required_since - $1
			WHERE $1 = ANY (required_roles)`, string(key)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM roles WHERE key = $1`, string(key)); err != nil {
			return err
		}
		deleted = d
		return nil
	})
	return deleted, err
}
