package web

import (
	"net/http"
	"strings"

	"hstun/internal/hsub/panel"
	"hstun/internal/hsub/users"
)

type attachView struct {
	Node     string   `json:"node"`
	Inbound  string   `json:"inbound"`
	Paths    []string `json:"paths"`
	State    string   `json:"state"`
	Err      string   `json:"error,omitempty"`
	Up       int64    `json:"up"`
	Down     int64    `json:"down"`
	LifeUp   int64    `json:"life_up"`
	LifeDown int64    `json:"life_down"`
	Lines    int      `json:"lines"`
	Online   int      `json:"online"`
	LastSeen int64    `json:"last_seen,omitempty"`
}

type userView struct {
	Name        string       `json:"name"`
	Title       string       `json:"title"`
	Note        string       `json:"note"`
	Enabled     bool         `json:"enabled"`
	State       string       `json:"state"` // enabled, disabled, expired, over
	Created     int64        `json:"created"`
	Expire      int64        `json:"expire"`
	Total       int64        `json:"total"`
	Reset       string       `json:"reset"`
	ResetDay    int          `json:"reset_day"`
	NextReset   int64        `json:"next_reset"`
	Mbit        int          `json:"mbit"`
	Interval    int          `json:"interval"`
	Up          int64        `json:"up"`
	Down        int64        `json:"down"`
	Online      int          `json:"online"`
	Attach      []attachView `json:"attach"`
	ManualLines int          `json:"manual_lines"`
	URL         string       `json:"url,omitempty"`
	Mirrors     []string     `json:"mirrors,omitempty"`
}

func (w *Web) userView(u users.User, detail bool) userView {
	now := w.now().Unix()
	v := userView{Name: u.Name, Title: u.Title, Note: u.Note, Enabled: u.Enabled, Created: u.Created.Unix(), Expire: u.Expire, Total: u.Total,
		Reset: u.Reset, ResetDay: u.ResetDay, NextReset: u.NextReset, Mbit: u.Mbit, Interval: u.Interval, ManualLines: len(u.HStun), Attach: []attachView{}}
	v.Up, v.Down = u.UsedBytes()
	switch {
	case !u.Enabled:
		v.State = "disabled"
	case u.Expire > 0 && now >= u.Expire:
		v.State = "expired"
	case u.Over:
		v.State = "over"
	default:
		v.State = "enabled"
	}
	for _, a := range u.Attach {
		st := a.State
		if st == "" {
			st = "pending"
		}
		p := a.Paths
		if p == nil {
			p = []string{}
		}
		v.Attach = append(v.Attach, attachView{Node: a.Node, Inbound: a.Inbound, Paths: p, State: st, Err: a.Err, Up: a.Up, Down: a.Down,
			LifeUp: a.LifeUp, LifeDown: a.LifeDown, Lines: len(a.Lines), Online: a.Online, LastSeen: a.LastSeen})
		v.Online += a.Online
	}
	if detail {
		v.URL = w.userURL(&u)
		v.Mirrors = w.mirrorURLs(&u)
	}
	return v
}

func (w *Web) userList(r *http.Request, s *session) (any, error) {
	f, err := w.readFile()
	if err != nil {
		return nil, err
	}
	out := make([]userView, 0, len(f.Users))
	for _, u := range f.Users {
		out = append(out, w.userView(u, false))
	}
	return map[string]any{"users": out}, nil
}

func (w *Web) userGet(r *http.Request, s *session) (any, error) {
	f, err := w.readFile()
	if err != nil {
		return nil, err
	}
	u := f.Find(r.PathValue("name"))
	if u == nil {
		return nil, notFoundErr("no such user")
	}
	return w.userView(*u, true), nil
}

type attachBody struct {
	Node    string   `json:"node"`
	Inbound string   `json:"inbound"`
	Paths   []string `json:"paths"`
}

// userBody carries the fields of a create or an update; a nil field is left as it is.
type userBody struct {
	Name     *string       `json:"name"`
	Title    *string       `json:"title"`
	Note     *string       `json:"note"`
	Enabled  *bool         `json:"enabled"`
	Expire   *int64        `json:"expire"`
	Total    *int64        `json:"total"`
	Reset    *string       `json:"reset"`
	ResetDay *int          `json:"reset_day"`
	Mbit     *int          `json:"mbit"`
	Interval *int          `json:"interval"`
	Attach   *[]attachBody `json:"attach"`
}

func (b userBody) apply(f *users.File, u *users.User, now int64) {
	if b.Title != nil {
		u.Title = strings.TrimSpace(*b.Title)
	}
	if b.Note != nil {
		u.Note = strings.TrimSpace(*b.Note)
	}
	if b.Enabled != nil {
		u.Enabled = *b.Enabled
	}
	if b.Expire != nil {
		u.Expire = max(0, *b.Expire)
	}
	if b.Total != nil {
		u.Total = max(0, *b.Total)
	}
	if b.Reset != nil {
		u.Reset = *b.Reset
		u.NextReset = 0 // the server sets the next time on its next pass
	}
	if b.ResetDay != nil {
		u.ResetDay = *b.ResetDay
		u.NextReset = 0
	}
	if b.Mbit != nil {
		u.Mbit = *b.Mbit
	}
	if b.Interval != nil {
		u.Interval = *b.Interval
	}
	if b.Attach != nil {
		var want []users.Attach
		for _, a := range *b.Attach {
			want = append(want, users.Attach{Node: a.Node, Inbound: a.Inbound, Paths: a.Paths})
		}
		panel.SetAttach(f, u, want, now)
	}
}

func (w *Web) userCreate(r *http.Request, s *session) (any, error) {
	var b userBody
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if b.Name == nil {
		return nil, badReq("a name is required")
	}
	if err := users.CheckNewName(*b.Name); err != nil {
		return nil, badReq(err.Error())
	}
	tok, err := users.NewToken()
	if err != nil {
		return nil, err
	}
	now := w.now()
	u := users.User{Name: *b.Name, Token: tok, Enabled: true, Created: now.UTC()}
	if err := w.update(func(f *users.File) error {
		if f.Find(u.Name) != nil {
			return conflict("a user with this name exists")
		}
		b.apply(f, &u, now.Unix())
		f.Users = append(f.Users, u)
		return nil
	}); err != nil {
		return nil, fileErr(err)
	}
	w.audit(s.user, w.clientIP(r), "user-add", u.Name, "")
	f, err := w.readFile()
	if err != nil {
		return nil, err
	}
	return w.userView(*f.Find(u.Name), true), nil
}

func (w *Web) userUpdate(r *http.Request, s *session) (any, error) {
	name := r.PathValue("name")
	var b userBody
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if b.Name != nil && *b.Name != name {
		return nil, badReq("a user cannot be renamed (its key on the exits carries the name): add a new user instead")
	}
	now := w.now().Unix()
	var detail []string
	if err := w.update(func(f *users.File) error {
		u := f.Find(name)
		if u == nil {
			return notFoundErr("no such user")
		}
		b.apply(f, u, now)
		return nil
	}); err != nil {
		return nil, fileErr(err)
	}
	if b.Enabled != nil {
		detail = append(detail, map[bool]string{true: "enabled", false: "disabled"}[*b.Enabled])
	}
	if b.Attach != nil {
		detail = append(detail, "inbounds")
	}
	if b.Total != nil || b.Expire != nil || b.Reset != nil {
		detail = append(detail, "limits")
	}
	w.audit(s.user, w.clientIP(r), "user-set", name, strings.Join(detail, ","))
	f, err := w.readFile()
	if err != nil {
		return nil, err
	}
	return w.userView(*f.Find(name), true), nil
}

func (w *Web) userDelete(r *http.Request, s *session) (any, error) {
	name := r.PathValue("name")
	keep := r.URL.Query().Get("keep_keys") == "1"
	if err := w.update(func(f *users.File) error {
		if f.Find(name) == nil {
			return notFoundErr("no such user")
		}
		return panel.RemoveUser(f, name, keep, w.now().Unix())
	}); err != nil {
		return nil, fileErr(err)
	}
	w.audit(s.user, w.clientIP(r), "user-remove", name, map[bool]string{true: "keep-keys"}[keep])
	return nil, nil
}

func (w *Web) userRotate(r *http.Request, s *session) (any, error) {
	name := r.PathValue("name")
	tok, err := users.NewToken()
	if err != nil {
		return nil, err
	}
	if err := w.update(func(f *users.File) error {
		u := f.Find(name)
		if u == nil {
			return notFoundErr("no such user")
		}
		u.Token = tok
		return nil
	}); err != nil {
		return nil, fileErr(err)
	}
	w.audit(s.user, w.clientIP(r), "user-rotate-token", name, "")
	f, err := w.readFile()
	if err != nil {
		return nil, err
	}
	return w.userView(*f.Find(name), true), nil
}

func (w *Web) userResetUsage(r *http.Request, s *session) (any, error) {
	name := r.PathValue("name")
	if err := w.update(func(f *users.File) error {
		u := f.Find(name)
		if u == nil {
			return notFoundErr("no such user")
		}
		for i := range u.Attach {
			u.Attach[i].NeedReset = true
		}
		return nil
	}); err != nil {
		return nil, fileErr(err)
	}
	w.audit(s.user, w.clientIP(r), "user-reset-usage", name, "")
	return nil, nil
}
