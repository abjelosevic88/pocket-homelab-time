package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
)

// Only what changed (docs/changes.md in pocket-homelab-core): next to the
// full export, GET /api/v1/pocket/changes lists what changed in a person's
// export since a cursor, deletions included, for a reader that comes back
// every night (Pocket Insights). It is part of the export: the same link
// scope (move:export), the same person, the same records.
//
// Kinds: "project" (an element of projects[]) and "entry" (an element of
// entries[]), by row id. The owner is the person's user id. Collected entries
// (time kept in another app) are not in the export, so they are not
// journalled: their owner is NULL. An entry shows its project's name and
// colour, so a project renamed, recoloured, moved or deleted is also a change
// of each of its entries (deleting it sets their project to none).
//
// Every column of an entry is in its element (only user_id is not, and it is
// the owner), so the entries' update trigger watches every column. A running
// timer's row is written only when it is edited or stopped; its duration_s
// grows while it runs without any write, so the feed lists it again when it
// stops, not every second.
var changeFeed = &core.ChangeFeed{Sources: []core.ChangeSource{
	{Kind: "project", Table: "projects", ID: "{row}.id", Owner: "{row}.user_id"},
	{Kind: "entry", Table: "entries", ID: "{row}.id", Owner: "CASE WHEN {row}.collected = 0 THEN {row}.user_id END"},
	{Kind: "entry", Table: "projects", Columns: []string{"id", "user_id", "name", "color"},
		Rows: "SELECT {row}.user_id AS owner, e.id AS id FROM entries e WHERE e.project_id = {row}.id AND e.user_id = {row}.user_id AND e.collected = 0"},
}}

// changeReader is the feed's side in Time, as the person the request acts for.
func (s *Server) changeReader() core.ChangeReader {
	return core.ChangeReader{
		Owner: func(r *http.Request) (string, error) {
			uid := actorID(r.Context())
			if uid == 0 {
				return "", errors.New("changes: nobody signed in")
			}
			return strconv.FormatInt(uid, 10), nil
		},
		Meta: func(*http.Request) (map[string]any, error) {
			d := newExportDoc()
			return map[string]any{"app": d.App, "version": d.Version, "exported_at": d.Exported}, nil
		},
		Load: s.feedLoad,
		IDs:  s.feedIDs,
	}
}

// feedLoad returns the records among ids the person's export holds, each as
// the export writes it (the same queries and the same types).
func (s *Server) feedLoad(r *http.Request, kind string, ids []string) (map[string]any, error) {
	ctx := r.Context()
	uid := actorID(ctx)
	nums := make([]int64, 0, len(ids))
	for _, id := range ids {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			nums = append(nums, n)
		}
	}
	out := map[string]any{}
	if len(nums) == 0 {
		return out, nil
	}
	switch kind {
	case "project":
		list, err := s.exportProjects(ctx, uid, nums)
		if err != nil {
			return nil, err
		}
		for _, p := range list {
			out[strconv.FormatInt(p.ID, 10)] = p
		}
	case "entry":
		list, err := s.exportEntries(ctx, uid, nums)
		if err != nil {
			return nil, err
		}
		for _, e := range list {
			out[strconv.FormatInt(e.ID, 10)] = e
		}
	default:
		return nil, fmt.Errorf("changes: no kind %q", kind)
	}
	return out, nil
}

// feedIDs lists every record of a kind the person's export holds.
func (s *Server) feedIDs(r *http.Request, kind string) ([]string, error) {
	ctx := r.Context()
	uid := actorID(ctx)
	var ids []int64
	var err error
	switch kind {
	case "project":
		ids, err = s.store.ProjectIDs(ctx, uid, exportArchivedProjects)
	case "entry":
		ids, err = s.store.EntryIDs(ctx, uid, exportEntryFilter(nil))
	default:
		return nil, fmt.Errorf("changes: no kind %q", kind)
	}
	if err != nil {
		return nil, err
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return out, nil
}
