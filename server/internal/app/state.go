package app

import (
	"context"
	"database/sql"
	"slices"
	"sort"
)

// Permission bits. They are sent to the client as plain numbers, so keep the
// total under 53 bits. web/src/lib/perms.ts mirrors this list.
type Perm int64

const (
	PermView Perm = 1 << iota
	PermSend
	PermAttach
	PermReact
	PermMentionEveryone
	PermManageMessages
	PermManageChannels
	PermManageRoles
	PermManageGuild
	PermKick
	PermBan
	PermInvite
	PermManageEmoji
	PermConnect
	PermSpeak
	PermVideo // Camera and screen share, at any quality.
	PermAdmin

	permAll     = PermAdmin<<1 - 1
	permDefault = PermView | PermSend | PermAttach | PermReact | PermInvite | PermConnect | PermSpeak | PermVideo
	permDM      = PermView | PermSend | PermAttach | PermReact | PermConnect | PermSpeak | PermVideo
)

func (p Perm) has(q Perm) bool { return p&q == q }

type User struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Avatar      string `json:"avatar"`
	Banner      string `json:"banner"`
	Bio         string `json:"bio"`
	Color       string `json:"color"`
}

const userCols = "u.id, u.username, u.display_name, u.avatar, u.banner, u.bio, u.color"

func (u *User) fields() []any {
	return []any{&u.ID, &u.Username, &u.DisplayName, &u.Avatar, &u.Banner, &u.Bio, &u.Color}
}

type Role struct {
	ID          string `json:"id"` // The @everyone role shares its guild's id.
	Name        string `json:"name"`
	Color       string `json:"color"`
	Position    int    `json:"position"`
	Permissions Perm   `json:"permissions"`
}

type Overwrite struct {
	RoleID string `json:"role_id"`
	Allow  Perm   `json:"allow"`
	Deny   Perm   `json:"deny"`
}

type Channel struct {
	ID            string      `json:"id"`
	GuildID       string      `json:"guild_id"`
	Type          string      `json:"type"` // text, voice, category or dm
	Name          string      `json:"name"`
	Topic         string      `json:"topic"`
	ParentID      string      `json:"parent_id"`
	Position      int         `json:"position"`
	Bitrate       int         `json:"bitrate"`
	UserLimit     int         `json:"user_limit"`
	LastMessageID string      `json:"last_message_id"`
	Overwrites    []Overwrite `json:"overwrites"`
	Permissions   Perm        `json:"permissions"`          // For the receiving user.
	Recipients    []User      `json:"recipients,omitempty"` // DMs only.
}

const channelCols = `c.id, COALESCE(c.guild_id, ''), c.type, c.name, c.topic, c.parent_id, c.position, c.bitrate, c.user_limit, c.last_message_id`

func scanChannel(r *sql.Rows, c *Channel) error {
	c.Overwrites = []Overwrite{}
	return r.Scan(&c.ID, &c.GuildID, &c.Type, &c.Name, &c.Topic, &c.ParentID, &c.Position, &c.Bitrate, &c.UserLimit, &c.LastMessageID)
}

type Member struct {
	User   User     `json:"user"`
	Nick   string   `json:"nick"`
	Roles  []string `json:"roles"`
	Status string   `json:"status"`
}

type Emoji struct {
	ID   string `json:"id"` // Also the id of the image file.
	Name string `json:"name"`
}

// Guild is a full snapshot of a server. Snapshots are immutable once cached.
type Guild struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Icon        string    `json:"icon"`
	Banner      string    `json:"banner"`
	OwnerID     string    `json:"owner_id"`
	Roles       []Role    `json:"roles"`
	Channels    []Channel `json:"channels"`
	Members     []Member  `json:"members"`
	Emojis      []Emoji   `json:"emojis"`
	Permissions Perm      `json:"permissions"`

	roleByID map[string]*Role
	memberBy map[string]*Member
}

func (g *Guild) member(userID string) *Member { return g.memberBy[userID] }

func (g *Guild) channel(id string) *Channel {
	for i := range g.Channels {
		if g.Channels[i].ID == id {
			return &g.Channels[i]
		}
	}
	return nil
}

// perms computes a member's permissions, for one channel if c is not nil.
func (g *Guild) perms(userID string, c *Channel) Perm {
	m := g.member(userID)
	if m == nil {
		return 0
	}
	if g.OwnerID == userID {
		return permAll
	}
	p := g.roleByID[g.ID].Permissions
	for _, id := range m.Roles {
		p |= g.roleByID[id].Permissions
	}
	if p.has(PermAdmin) {
		return permAll
	}
	if c == nil {
		return p
	}
	// @everyone first, then all of the member's roles together, allow winning.
	var allow, deny Perm
	for _, o := range c.Overwrites {
		if o.RoleID == g.ID {
			p = p&^o.Deny | o.Allow
		} else if slices.Contains(m.Roles, o.RoleID) {
			allow |= o.Allow
			deny |= o.Deny
		}
	}
	p = p&^deny | allow
	if !p.has(PermView) {
		return 0
	}
	return p
}

// topRole is the highest role position a member holds; the owner outranks all.
func (g *Guild) topRole(userID string) int {
	if g.OwnerID == userID {
		return 1 << 30
	}
	top := 0
	if m := g.member(userID); m != nil {
		for _, id := range m.Roles {
			top = max(top, g.roleByID[id].Position)
		}
	}
	return top
}

// viewFor is the guild as one member may see it.
func (g *Guild) viewFor(userID string, statusOf func(string) string) *Guild {
	v := *g
	v.Permissions = g.perms(userID, nil)
	v.Channels = []Channel{}
	for _, c := range g.Channels {
		if c.Permissions = g.perms(userID, &c); c.Permissions.has(PermView) {
			v.Channels = append(v.Channels, c)
		}
	}
	v.Members = slices.Clone(g.Members)
	for i := range v.Members {
		v.Members[i].Status = statusOf(v.Members[i].User.ID)
	}
	return &v
}

// guild returns a cached snapshot, or nil if the guild does not exist.
func (a *App) guild(ctx context.Context, id string) (*Guild, error) {
	a.guildMu.Lock()
	defer a.guildMu.Unlock()
	if g := a.guilds[id]; g != nil {
		return g, nil
	}
	g, err := a.loadGuild(ctx, id)
	if err == nil && g != nil {
		a.guilds[id] = g
	}
	return g, err
}

func (a *App) forgetGuild(id string) {
	a.guildMu.Lock()
	delete(a.guilds, id)
	a.guildMu.Unlock()
}

func (a *App) loadGuild(ctx context.Context, id string) (*Guild, error) {
	g := &Guild{ID: id, roleByID: map[string]*Role{}, memberBy: map[string]*Member{}}
	err := a.db.QueryRowContext(ctx, "SELECT name, icon, banner, owner_id FROM guilds WHERE id = ?", id).
		Scan(&g.Name, &g.Icon, &g.Banner, &g.OwnerID)
	if err == sql.ErrNoRows {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if g.Roles, err = list(ctx, a.db, func(r *sql.Rows, v *Role) error {
		return r.Scan(&v.ID, &v.Name, &v.Color, &v.Position, &v.Permissions)
	}, "SELECT id, name, color, position, permissions FROM roles WHERE guild_id = ? ORDER BY position DESC, id", id); err != nil {
		return nil, err
	}
	for i := range g.Roles {
		g.roleByID[g.Roles[i].ID] = &g.Roles[i]
	}
	if g.Channels, err = list(ctx, a.db, scanChannel,
		"SELECT "+channelCols+" FROM channels c WHERE guild_id = ? ORDER BY position, id", id); err != nil {
		return nil, err
	}
	type ow struct {
		ch string
		o  Overwrite
	}
	ows, err := list(ctx, a.db, func(r *sql.Rows, v *ow) error {
		return r.Scan(&v.ch, &v.o.RoleID, &v.o.Allow, &v.o.Deny)
	}, "SELECT o.channel_id, o.role_id, o.allow, o.deny FROM overwrites o JOIN channels c ON c.id = o.channel_id WHERE c.guild_id = ?", id)
	if err != nil {
		return nil, err
	}
	for _, o := range ows {
		c := g.channel(o.ch)
		c.Overwrites = append(c.Overwrites, o.o)
	}
	if g.Members, err = list(ctx, a.db, func(r *sql.Rows, v *Member) error {
		v.Roles = []string{}
		return r.Scan(append(v.User.fields(), &v.Nick)...)
	}, "SELECT "+userCols+", m.nick FROM members m JOIN users u ON u.id = m.user_id WHERE m.guild_id = ?", id); err != nil {
		return nil, err
	}
	sort.Slice(g.Members, func(i, j int) bool { return g.Members[i].User.Username < g.Members[j].User.Username })
	for i := range g.Members {
		g.memberBy[g.Members[i].User.ID] = &g.Members[i]
	}
	mrs, err := list(ctx, a.db, func(r *sql.Rows, v *[2]string) error { return r.Scan(&v[0], &v[1]) },
		"SELECT user_id, role_id FROM member_roles WHERE guild_id = ?", id)
	if err != nil {
		return nil, err
	}
	for _, mr := range mrs {
		if m := g.memberBy[mr[0]]; m != nil && g.roleByID[mr[1]] != nil {
			m.Roles = append(m.Roles, mr[1])
		}
	}
	g.Emojis, err = list(ctx, a.db, func(r *sql.Rows, v *Emoji) error { return r.Scan(&v.ID, &v.Name) },
		"SELECT id, name FROM emojis WHERE guild_id = ? ORDER BY name", id)
	return g, err
}

// access is what a user may do in a channel, plus who else can see it.
type access struct {
	channel *Channel
	guild   *Guild // nil for DMs
	perms   Perm
}

// viewers lists the users who can see the channel.
func (ac *access) viewers() []string {
	var out []string
	if ac.guild == nil {
		for _, u := range ac.channel.Recipients {
			out = append(out, u.ID)
		}
		return out
	}
	for _, m := range ac.guild.Members {
		if ac.guild.perms(m.User.ID, ac.channel).has(PermView) {
			out = append(out, m.User.ID)
		}
	}
	return out
}

// access resolves a channel for a user. A channel the user can't see is
// reported as missing so its existence doesn't leak.
func (a *App) access(ctx context.Context, userID, channelID string, need Perm) (*access, error) {
	cs, err := list(ctx, a.db, scanChannel, "SELECT "+channelCols+" FROM channels c WHERE c.id = ?", channelID)
	if err != nil {
		return nil, err
	}
	if len(cs) == 0 {
		return nil, errNotFound
	}
	c := &cs[0]
	ac := &access{channel: c}
	if c.GuildID == "" {
		if c.Recipients, err = a.dmRecipients(ctx, c.ID); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(c.Recipients, func(u User) bool { return u.ID == userID }) {
			ac.perms = permDM
		}
	} else {
		g, err := a.guild(ctx, c.GuildID)
		if err != nil {
			return nil, err
		}
		if g == nil || g.channel(c.ID) == nil {
			return nil, errNotFound
		}
		ac.guild, ac.channel = g, g.channel(c.ID)
		ac.perms = g.perms(userID, ac.channel)
	}
	if !ac.perms.has(PermView) {
		return nil, errNotFound
	}
	if !ac.perms.has(need) {
		return nil, errForbidden
	}
	return ac, nil
}

func (a *App) dmRecipients(ctx context.Context, channelID string) ([]User, error) {
	return list(ctx, a.db, func(r *sql.Rows, u *User) error { return r.Scan(u.fields()...) },
		"SELECT "+userCols+" FROM dm_members d JOIN users u ON u.id = d.user_id WHERE d.channel_id = ? ORDER BY u.id", channelID)
}

// guildAccess resolves a guild for one of its members.
func (a *App) guildAccess(ctx context.Context, userID, guildID string, need Perm) (*Guild, error) {
	g, err := a.guild(ctx, guildID)
	if err != nil {
		return nil, err
	}
	if g == nil || g.member(userID) == nil {
		return nil, errNotFound
	}
	if !g.perms(userID, nil).has(need) {
		return nil, errForbidden
	}
	return g, nil
}

// contacts lists everyone who shares a guild or DM with a user, themselves included.
func (a *App) contacts(ctx context.Context, userID string) ([]string, error) {
	return list(ctx, a.db, scanString, `
		SELECT o.user_id FROM members m JOIN members o ON o.guild_id = m.guild_id WHERE m.user_id = ?1
		UNION SELECT o.user_id FROM dm_members m JOIN dm_members o ON o.channel_id = m.channel_id WHERE m.user_id = ?1
		UNION SELECT ?1`, userID)
}
