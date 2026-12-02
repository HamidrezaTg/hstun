//go:build linux

package mobile

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"hstun/internal/testutil"
	"hstun/internal/xrun/xruntest"
)

// poolProfile is a pool profile in proxy mode over members given as JSON profiles. The members' exit lookups are cached
// (exit_at is now), so the tests need no ipwho.is; the probes go to the local ping page.
func poolProfile(t *testing.T, proxy, ping string, hot int, country string, members ...map[string]any) string {
	var ms []map[string]any
	for _, m := range members {
		id := m["id"].(string)
		prof := m["profile"].(map[string]any)
		prof["ping_url"] = ping
		ms = append(ms, map[string]any{"id": id, "name": id, "profile": prof, "exit_ip": m["exit_ip"], "exit_code": m["exit_code"], "exit_at": time.Now().Unix(), "latency_ms": m["ms"]})
	}
	return profileJSON(t, map[string]any{"proxy_listen": proxy, "pool": map[string]any{"hot": hot, "exit_country": country, "members": ms}})
}

func poolStats(t *testing.T) map[string]any {
	var m map[string]any
	if err := json.Unmarshal([]byte(Stats()), &m); err != nil {
		t.Fatal(err)
	}
	p, _ := m["pool"].(map[string]any)
	return p
}

func memberStat(p map[string]any, id string) map[string]any {
	ms, _ := p["members"].([]any)
	for _, x := range ms {
		if m := x.(map[string]any); m["id"] == id {
			return m
		}
	}
	return nil
}

func waitPool(t *testing.T, what string, f func(p map[string]any) bool) map[string]any {
	t.Helper()
	var p map[string]any
	for i := 0; i < 300; i++ {
		if p = poolStats(t); p != nil && f(p) {
			return p
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("pool never reached: %s (%v)", what, p)
	return nil
}

func echoRound(c interface {
	io.ReadWriter
	SetDeadline(time.Time) error
}, msg []byte) error {
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err := c.Write(msg); err != nil {
		return err
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil {
		return err
	}
	if !bytes.Equal(got, msg) {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// Two real hstun exits and a local Xray server in one pool (hot 2 of 3): streams spread over the two hot members; killing one
// exit moves new streams to the other at once, the stream that lived on the other keeps working, and the idle Xray member takes
// the dead one's place.
func TestPoolOverTwoHstunExitsAndXrayFailsOver(t *testing.T) {
	ping := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	t.Cleanup(ping.Close)
	echo := testutil.Echo(t)
	codeA, killA := exitUDPStop(t, false, "")
	codeB, _ := exitUDPStop(t, false, "")
	proxy := freePort(t)
	prof := poolProfile(t, proxy, ping.URL, 2, "",
		map[string]any{"id": "a", "ms": 10, "exit_ip": "46.0.0.1", "exit_code": "DE", "profile": map[string]any{"code": codeA}},
		map[string]any{"id": "b", "ms": 20, "exit_ip": "46.0.0.1", "exit_code": "DE", "profile": map[string]any{"code": codeB}},
		map[string]any{"id": "x", "ms": 30, "exit_ip": "46.0.0.1", "exit_code": "DE", "profile": map[string]any{"xray": xruntest.VLESS(t), "proxy_private": true}})
	if err := Start(prof, -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	p := waitPool(t, "a and b hot", func(p map[string]any) bool {
		return memberStat(p, "a")["state"] == "hot" && memberStat(p, "b")["state"] == "hot"
	})
	if memberStat(p, "x")["state"] != "idle" {
		t.Fatalf("the Xray member must stay idle: %v", p)
	}
	if p["state"] != "up" || p["exit_now"] != "46.0.0.1" {
		t.Fatalf("pool: %v", p)
	}

	s1, err := socks(proxy, echo)
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()
	s2, err := socks(proxy, echo)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	p = poolStats(t)
	if memberStat(p, "a")["active"] != float64(1) || memberStat(p, "b")["active"] != float64(1) {
		t.Fatalf("the two streams must be on different members: %v", p)
	}
	for _, c := range []interface {
		io.ReadWriter
		SetDeadline(time.Time) error
	}{s1, s2} {
		if err := echoRound(c, []byte("before")); err != nil {
			t.Fatalf("echo before: %v", err)
		}
	}

	killA() // mid-session: one of the streams is on it
	// new streams work right away, whatever the pool has noticed yet
	for i := 0; i < 5; i++ {
		c, err := socks(proxy, echo)
		if err != nil {
			t.Fatalf("new stream %d after the kill: %v", i, err)
		}
		if err := echoRound(c, []byte("after")); err != nil {
			t.Fatalf("echo on new stream %d: %v", i, err)
		}
		defer c.Close()
	}
	// of the two old streams exactly the one on b still works
	alive := 0
	for _, c := range []interface {
		io.ReadWriter
		SetDeadline(time.Time) error
	}{s1, s2} {
		if echoRound(c, bytes.Repeat([]byte("z"), 100000)) == nil {
			alive++
		}
	}
	if alive != 1 {
		t.Fatalf("%d of the two old streams survive, want exactly the one on the live exit", alive)
	}
	p = waitPool(t, "a down, x hot", func(p map[string]any) bool {
		return memberStat(p, "a")["state"] == "down" && memberStat(p, "x")["state"] == "hot"
	})
	if memberStat(p, "b")["state"] != "hot" {
		t.Fatalf("b must stay hot: %v", p)
	}
	if bd, _ := memberStat(p, "a")["bytes_down"].(float64); bd == 0 {
		t.Fatalf("a's bytes were lost: %v", memberStat(p, "a"))
	}
	// the Xray member now carries streams too
	for i := 0; i < 6; i++ {
		c, err := socks(proxy, echo)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	if o, _ := memberStat(poolStats(t), "x")["opened"].(float64); o == 0 {
		t.Fatal("the replacement member got no streams")
	}
}

// A pool restricted to one exit: all of the group down means the pool is down and refuses, it does not use a
// member of another group.
func TestPoolExitGroupDownRefuses(t *testing.T) {
	ping := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	t.Cleanup(ping.Close)
	echo := testutil.Echo(t)
	code, kill := exitUDPStop(t, false, "")
	other := xruntest.VLESS(t)
	proxy := freePort(t)
	prof := poolProfile(t, proxy, ping.URL, 1, "de",
		map[string]any{"id": "g", "ms": 10, "exit_ip": "46.0.0.1", "exit_code": "DE", "profile": map[string]any{"code": code}},
		map[string]any{"id": "o", "ms": 5, "exit_ip": "95.0.0.9", "exit_code": "FI", "profile": map[string]any{"xray": other, "proxy_private": true}})
	if err := Start(prof, -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	waitPool(t, "g hot", func(p map[string]any) bool { return memberStat(p, "g")["state"] == "hot" })
	c, err := socks(proxy, echo)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	kill()
	// the app keeps trying: a burst of failed dials makes the pool probe at once, and the failed probe marks g down
	waitPool(t, "group down", func(p map[string]any) bool {
		if c, err := socks(proxy, echo); err == nil {
			c.Close()
		}
		return p["state"] == "down"
	})
	if c, err := socks(proxy, echo); err == nil {
		c.Close()
		t.Fatal("the pool carried traffic with its whole exit group down")
	}
	if memberStat(poolStats(t), "o")["state"] != "idle" {
		t.Fatal("the member of another exit was started")
	}
}

func exitInfoServer(t *testing.T, ip string) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"success":true,"ip":"`+ip+`","country":"Testland","country_code":"tl"}`)
	}))
	t.Cleanup(srv.Close)
	old := exitInfoURL
	exitInfoURL = srv.URL
	t.Cleanup(func() { exitInfoURL = old })
}

func TestExitInfoForHstunAndXray(t *testing.T) {
	exitInfoServer(t, "203.0.113.7")
	for name, prof := range map[string]string{
		"hstun": profileJSON(t, map[string]any{"code": exitFor(t)}),
		"xray":  profileJSON(t, map[string]any{"xray": xruntest.VLESS(t), "proxy_private": true}),
	} {
		var r struct{ IP, Country, Code, Error string }
		if err := json.Unmarshal([]byte(ExitInfoFor(prof, nil)), &r); err != nil {
			t.Fatal(err)
		}
		if r.Error != "" || r.IP != "203.0.113.7" || r.Country != "Testland" || r.Code != "TL" {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	// a dead profile answers with an error within the budget
	var r struct{ Error string }
	_ = json.Unmarshal([]byte(exitInfoFor(profileJSON(t, map[string]any{"xray": "vless://5783a3e7-e373-51cd-8642-c83782b807c5@127.0.0.1:9?type=tcp&encryption=none&security=none", "proxy_private": true}), nil, 3*time.Second)), &r)
	if r.Error == "" {
		t.Fatal("a dead server must give an error")
	}
}

// The first probe asks for the exit address when the app has none cached, and the pool reports it (the app stores it).
func TestPoolLearnsTheExitFromTheFirstProbe(t *testing.T) {
	exitInfoServer(t, "203.0.113.7")
	ping := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	t.Cleanup(ping.Close)
	proxy := freePort(t)
	prof := profileJSON(t, map[string]any{"proxy_listen": proxy, "pool": map[string]any{"hot": 1, "members": []any{
		map[string]any{"id": "x", "name": "x", "profile": map[string]any{"xray": xruntest.VLESS(t), "proxy_private": true, "ping_url": ping.URL}},
	}}})
	if err := Start(prof, -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	p := waitPool(t, "hot with exit", func(p map[string]any) bool { return memberStat(p, "x")["state"] == "hot" })
	m := memberStat(p, "x")
	if m["exit_ip"] != "203.0.113.7" || m["exit_code"] != "TL" || m["exit_country"] != "Testland" || p["exit_now"] != "203.0.113.7" {
		t.Fatalf("exit info not learned: %v", p)
	}
}
