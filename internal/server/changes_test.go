package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-time/internal/store"
)

// feedOf reads the change feed as tok, with the query given.
func (a *app) feedOf(tok, query string) core.Changes {
	a.t.Helper()
	var c core.Changes
	if code := a.into(tok, "GET", core.ChangesPath+"?"+query, &c); code != 200 || c.Format != core.ChangesFormat {
		a.t.Fatalf("changes?%s = %d %+v", query, code, c)
	}
	return c
}

// exportOf reads the person's export: its top-level scalars, and each
// element of projects[] and entries[] by "project:<id>" / "entry:<id>".
func (a *app) exportOf(tok string) (map[string]any, map[string]any) {
	a.t.Helper()
	code, raw := a.raw(tok, "GET", "/api/v1/export.json", "", nil)
	var doc map[string]any
	if code != 200 || json.Unmarshal(raw, &doc) != nil {
		a.t.Fatalf("export = %d %s", code, raw)
	}
	top, elems := map[string]any{}, map[string]any{}
	for k, v := range doc {
		switch k {
		case "projects", "entries":
			list, _ := v.([]any)
			for _, el := range list {
				m := el.(map[string]any)
				elems[map[string]string{"projects": "project", "entries": "entry"}[k]+":"+strconv.FormatInt(int64(num(m, "id")), 10)] = m
			}
		default:
			top[k] = v
		}
	}
	return top, elems
}

// records turns the feed's changes into kind:id → record (nil = a deletion),
// failing on a record listed twice.
func records(t *testing.T, c core.Changes) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, ch := range c.Changes {
		k := ch.Kind + ":" + ch.ID
		if _, dup := out[k]; dup {
			t.Fatalf("%s listed twice", k)
		}
		switch ch.Op {
		case "upsert":
			if ch.Record == nil {
				t.Fatalf("%s: an upsert without its record", k)
			}
			out[k] = ch.Record
		case "delete":
			out[k] = nil
		default:
			t.Fatalf("%s: op %q", k, ch.Op)
		}
	}
	return out
}

// sameElement reports how a feed record differs from the export's element
// ("" = it does not). A running entry's duration_s grows by the second
// between two reads, so it is compared to within a few seconds.
func sameElement(feed, export any) string {
	f, _ := feed.(map[string]any)
	e, _ := export.(map[string]any)
	if f == nil || e == nil {
		return fmt.Sprintf("feed %v, export %v", feed, export)
	}
	if f["running"] == true && e["running"] == true {
		if math.Abs(num(f, "duration_s")-num(e, "duration_s")) > 5 {
			return fmt.Sprintf("running duration_s %v vs %v", f["duration_s"], e["duration_s"])
		}
		f, e = clone(f), clone(e)
		delete(f, "duration_s")
		delete(e, "duration_s")
	}
	if !reflect.DeepEqual(f, e) {
		fj, _ := json.Marshal(f)
		ej, _ := json.Marshal(e)
		return fmt.Sprintf("feed %s\n export %s", fj, ej)
	}
	return ""
}

func clone(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func keysOf(m map[string]any) string {
	var k []string
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return strings.Join(k, " ")
}

// feedTime is what the feed tests start from: ids by name.
type feedTime map[string]int64

// feedData gives Alice projects (one archived, one with a client), entries
// with and without a project (tags, a note, sent to another app), a running
// timer and time collected from Guitar; Bob a project and an entry of his own.
func feedData(a *app) feedTime {
	a.t.Helper()
	ids := feedTime{}
	ago := func(h float64) string {
		return time.Now().Add(-time.Duration(h * float64(time.Hour))).Format(time.RFC3339)
	}
	ids["website"] = a.project(a.alice, "Website", "Acme", true)
	ids["book"] = a.project(a.alice, "Book", "", false)
	ids["garden"] = a.project(a.alice, "Garden", "", false)
	a.ok(a.alice, "PUT", fmt.Sprintf("/api/v1/projects/%d", ids["book"]), map[string]any{"archived": true, "color": "#aa3355"})
	ids["homepage"] = a.logTime(a.alice, map[string]any{"title": "Homepage", "project_id": ids["website"], "tags": "design, web"}, ago(50), 90)
	ids["invoice"] = a.logTime(a.alice, map[string]any{"title": "Invoice run", "project_id": ids["website"], "note": "March"}, ago(26), 20)
	ids["reading"] = a.logTime(a.alice, map[string]any{"title": "Reading", "billable": true}, ago(28), 45)
	ids["chapter"] = a.logTime(a.alice, map[string]any{"title": "Chapter 2", "project_id": ids["book"]}, ago(30), 60)
	ids["digging"] = a.logTime(a.alice, map[string]any{"title": "Digging", "project_id": ids["garden"]}, ago(5), 30)
	ids["issue"] = a.logTime(a.alice, map[string]any{"app": "projects", "app_ref": "issue:ATH-7", "app_label": "ATH-7 Login", "deliver": false}, ago(3), 15)
	run := a.ok(a.alice, "POST", "/api/v1/timer/start", map[string]any{"title": "Deploy", "project_id": ids["website"], "started_at": ago(0.5)})
	ids["running"] = int64(num(sub(run, "running"), "id"))
	today := store.Today()
	st := time.Now().Add(-2 * time.Hour)
	if _, err := a.st.ReplaceCollected(context.Background(), a.ids["Alice"], "guitar", store.AddDays(today, -7), today, []store.Entry{
		{Title: "Blackbird", StartedAt: store.Stamp(st), EndedAt: store.Stamp(st.Add(20 * time.Minute)), Date: store.LocalDate(st), DurationS: 1200, ExternalID: "guitar:1"},
	}); err != nil {
		a.t.Fatal(err)
	}
	ids["bobs"] = a.project(a.bob, "Bob's own", "Globex", true)
	ids["bobwork"] = a.logTime(a.bob, map[string]any{"title": "Bob's work", "project_id": ids["bobs"]}, ago(4), 40)
	if ids["running"] == 0 {
		a.t.Fatalf("the timer did not start: %v", run)
	}
	return ids
}

// The full listing is the export: the same elements, each exactly as the
// export writes it, nothing more (no collected time, nobody else's), and
// the export's top-level facts as meta.
func TestChangeFeedFullIsTheExport(t *testing.T) {
	a, _ := capApp(t)
	ids := feedData(a)
	for _, who := range []struct{ name, tok, link string }{{"alice", a.alice, "pcx_alice_export"}, {"bob", a.bob, "pcx_bob_export"}} {
		full := a.feedOf(who.tok, "full=1")
		top, exp := a.exportOf(who.tok)
		if !full.Full || full.Reset || full.More || full.Cursor == "" {
			t.Fatalf("%s: full listing %+v", who.name, full)
		}
		got := records(t, full)
		if keysOf(got) != keysOf(exp) {
			t.Fatalf("%s: the full listing holds\n %s\nthe export\n %s", who.name, keysOf(got), keysOf(exp))
		}
		for k, rec := range got {
			if rec == nil {
				t.Fatalf("%s: %s a deletion in the full listing", who.name, k)
			}
			if d := sameElement(rec, exp[k]); d != "" {
				t.Errorf("%s: %s differs from the export:\n %s", who.name, k, d)
			}
		}
		// meta: the export's top-level scalars (there is no schema_version)
		delete(top, "exported_at")
		meta := clone(full.Meta)
		if _, ok := meta["exported_at"].(string); !ok {
			t.Fatalf("%s: meta without exported_at: %v", who.name, full.Meta)
		}
		delete(meta, "exported_at")
		if !reflect.DeepEqual(meta, top) || meta["app"] != "pocket-time" {
			t.Fatalf("%s: meta %v, the export's top level %v", who.name, full.Meta, top)
		}
		// through a Pocket Move link (move:export) it is the same person's listing
		if viaLink := records(t, a.feedOf(who.link, "full=1")); keysOf(viaLink) != keysOf(got) {
			t.Fatalf("%s: through the link\n %s\nsigned in\n %s", who.name, keysOf(viaLink), keysOf(got))
		}
	}

	// what Alice's listing holds, by name: every project (archived too), her
	// own entries with and without a project, the running timer; not the
	// time collected from Guitar, not Bob's
	alice := records(t, a.feedOf(a.alice, "full=1"))
	for _, n := range []string{"website", "book", "garden"} {
		if alice[fmt.Sprintf("project:%d", ids[n])] == nil {
			t.Errorf("project %s missing", n)
		}
	}
	for _, n := range []string{"homepage", "invoice", "reading", "chapter", "digging", "issue", "running"} {
		if alice[fmt.Sprintf("entry:%d", ids[n])] == nil {
			t.Errorf("entry %s missing", n)
		}
	}
	if len(alice) != 3+7 {
		t.Errorf("alice's listing: %s", keysOf(alice))
	}
	if _, ok := alice[fmt.Sprintf("project:%d", ids["bobs"])]; ok {
		t.Error("bob's project in alice's listing")
	}
	run := alice[fmt.Sprintf("entry:%d", ids["running"])].(map[string]any)
	if run["running"] != true || run["project_name"] != "Website" {
		t.Errorf("the running timer: %v", run)
	}
	if nop := alice[fmt.Sprintf("entry:%d", ids["reading"])].(map[string]any); nop["project_id"] != nil {
		t.Errorf("an entry without a project: %v", nop)
	}
}

// From a cursor the feed lists what changed in the person's export and only
// that: an edit, a new entry, a deletion, a project renamed (its entries
// with the new name) and one deleted (its entries left without a project),
// each as the export now writes it; another person's changes and collected
// time are not listed.
func TestChangeFeedSinceCursor(t *testing.T) {
	a, _ := capApp(t)
	ids := feedData(a)
	cur := a.feedOf(a.alice, "full=1").Cursor
	bobCur := a.feedOf(a.bob, "full=1").Cursor
	if c := a.feedOf(a.alice, "since="+cur); c.Reset || len(c.Changes) != 0 || c.Cursor != cur {
		t.Fatalf("nothing changed yet: %+v", c)
	}

	a.ok(a.alice, "PUT", fmt.Sprintf("/api/v1/entries/%d", ids["homepage"]), map[string]any{"title": "Homepage copy"})
	fresh := a.logTime(a.alice, map[string]any{"title": "Fresh", "project_id": ids["book"]}, time.Now().Add(-90*time.Minute).Format(time.RFC3339), 10)
	a.ok(a.alice, "DELETE", fmt.Sprintf("/api/v1/entries/%d", ids["reading"]), nil)
	a.ok(a.alice, "PUT", fmt.Sprintf("/api/v1/projects/%d", ids["website"]), map[string]any{"name": "Website 2"})
	a.ok(a.alice, "DELETE", fmt.Sprintf("/api/v1/projects/%d", ids["garden"]), nil)
	a.ok(a.alice, "POST", "/api/v1/timer/stop", map[string]any{})
	// not in the export, so not listed: collected time changes, Bob's edits
	today := store.Today()
	st := time.Now().Add(-2 * time.Hour)
	if _, err := a.st.ReplaceCollected(context.Background(), a.ids["Alice"], "guitar", store.AddDays(today, -7), today, []store.Entry{
		{Title: "Wonderwall", StartedAt: store.Stamp(st), EndedAt: store.Stamp(st.Add(15 * time.Minute)), Date: store.LocalDate(st), DurationS: 900, ExternalID: "guitar:2"},
	}); err != nil {
		t.Fatal(err)
	}
	a.ok(a.bob, "PUT", fmt.Sprintf("/api/v1/projects/%d", ids["bobs"]), map[string]any{"name": "Bob's renamed"})
	a.ok(a.bob, "PUT", fmt.Sprintf("/api/v1/entries/%d", ids["bobwork"]), map[string]any{"title": "Bob's edit"})

	c := a.feedOf(a.alice, "since="+cur)
	if c.Reset || c.Full || c.More || c.Since != cur || c.Cursor == cur || c.Meta["app"] != "pocket-time" {
		t.Fatalf("since the cursor: %+v", c)
	}
	got := records(t, c)
	k := func(kind, name string) string { return fmt.Sprintf("%s:%d", kind, ids[name]) }
	want := map[string]bool{ // true = still there (an upsert)
		k("entry", "homepage"): true, fmt.Sprintf("entry:%d", fresh): true, k("entry", "reading"): false,
		k("project", "website"): true, k("entry", "invoice"): true, k("entry", "running"): true, // renamed, its entries
		k("project", "garden"): false, k("entry", "digging"): true, // deleted, its entry without a project
	}
	wantKeys := map[string]any{}
	for key := range want {
		wantKeys[key] = true
	}
	if keysOf(got) != keysOf(wantKeys) {
		t.Fatalf("listed\n %s\nwant\n %s", keysOf(got), keysOf(wantKeys))
	}
	_, exp := a.exportOf(a.alice)
	for key, upsert := range want {
		if !upsert {
			if got[key] != nil {
				t.Errorf("%s should be a deletion: %v", key, got[key])
			}
			if _, ok := exp[key]; ok {
				t.Errorf("%s is deleted but still in the export", key)
			}
			continue
		}
		if d := sameElement(got[key], exp[key]); d != "" {
			t.Errorf("%s differs from the export:\n %s", key, d)
		}
	}
	rec := func(key string) map[string]any { m, _ := got[key].(map[string]any); return m }
	if r := rec(k("entry", "homepage")); r["title"] != "Homepage copy" || r["project_name"] != "Website 2" {
		t.Errorf("the edited entry: %v", r)
	}
	for _, n := range []string{"invoice", "running"} {
		if r := rec(k("entry", n)); r["project_name"] != "Website 2" {
			t.Errorf("%s under the renamed project: %v", n, r)
		}
	}
	if r := rec(k("entry", "running")); r["running"] != false || r["ended_at"] == "" {
		t.Errorf("the stopped timer: %v", r)
	}
	if r := rec(k("entry", "digging")); r["project_id"] != nil || r["project_name"] != nil {
		t.Errorf("the entry of the deleted project: %v", r)
	}

	// asked again with the new cursor: nothing
	if again := a.feedOf(a.alice, "since="+c.Cursor); again.Reset || len(again.Changes) != 0 {
		t.Fatalf("again: %+v", again)
	}
	// Bob's feed lists his own changes and none of Alice's
	b := records(t, a.feedOf(a.bob, "since="+bobCur))
	wantBob := map[string]any{k("project", "bobs"): true, k("entry", "bobwork"): true}
	if keysOf(b) != keysOf(wantBob) {
		t.Fatalf("bob's changes: %s", keysOf(b))
	}
	if r, _ := b[k("entry", "bobwork")].(map[string]any); r["title"] != "Bob's edit" || r["project_name"] != "Bob's renamed" {
		t.Errorf("bob's entry: %v", r)
	}
	// a cursor the feed did not give: a reset
	if r := a.feedOf(a.alice, "since=v1.nope.3.4"); !r.Reset || len(r.Changes) != 0 || r.Cursor == "" {
		t.Fatalf("a foreign cursor: %+v", r)
	}
}

// Only a link with move:export reaches the feed, and only to read it.
func TestChangeFeedLinkScope(t *testing.T) {
	a, _ := capApp(t)
	for _, c := range []struct {
		tok, method string
		ok          bool
	}{
		{"pcx_alice_export", "GET", true},
		{"pcx_bob_export", "GET", true},
		{"pcx_alice_export", "POST", false},
		{"pcx_alice_import", "GET", false},
		{"pcx_alice_read", "GET", false},
		{"pcx_alice_write", "GET", false},
		{"pcx_alice_search", "GET", false},
		{"pcx_alice_day", "GET", false},
		{"pcx_alice_widget", "GET", false},
		{"pcx_alice_capture", "GET", false},
	} {
		code, body := a.raw(c.tok, c.method, core.ChangesPath+"?full=1", "", nil)
		if (code == 200) != c.ok || (!c.ok && code != http.StatusForbidden && code != http.StatusMethodNotAllowed) {
			t.Errorf("%s %s → %d (%s)", c.tok, c.method, code, body)
		}
	}
	// the export token reaches nothing else new
	if code, _ := a.raw("pcx_alice_export", "GET", "/api/v1/entries", "", nil); code != http.StatusForbidden {
		t.Errorf("move:export on /entries → %d", code)
	}
	req := httptest.NewRequest("GET", core.ChangesPath, nil)
	if !linkAllows([]string{core.ScopeMoveExport}, req) || linkAllows([]string{"time:read", "time:write", core.ScopeMoveImport}, req) {
		t.Error("linkAllows on the change feed")
	}
}
