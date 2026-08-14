package app

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

func filterFeverItems(all []feed.Item, q url.Values) []feed.Item {
	if ids := strings.TrimSpace(q.Get("with_ids")); ids != "" {
		wanted := make(map[int64]bool, 50)
		for _, raw := range strings.Split(ids, ",") {
			if len(wanted) >= 50 {
				break
			}
			if id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil && id > 0 {
				wanted[id] = true
			}
		}
		out := make([]feed.Item, 0, len(wanted))
		for _, it := range all {
			if wanted[it.ID] {
				out = append(out, it)
			}
		}
		return out
	}

	if _, hasSince := q["since_id"]; hasSince {
		since, _ := strconv.ParseInt(q.Get("since_id"), 10, 64)
		out := make([]feed.Item, 0, 50)
		for _, it := range all {
			if it.ID <= since {
				continue
			}
			out = append(out, it)
			if len(out) == 50 {
				break
			}
		}
		return out
	}

	maxID := int64(0)
	if _, hasMax := q["max_id"]; hasMax {
		maxID, _ = strconv.ParseInt(q.Get("max_id"), 10, 64)
	}
	candidates := make([]feed.Item, 0, len(all))
	for _, it := range all {
		if maxID > 0 && it.ID >= maxID {
			continue
		}
		candidates = append(candidates, it)
	}
	if len(candidates) > 50 {
		candidates = candidates[len(candidates)-50:]
	}
	return candidates
}

func joinFeverIDs(ids []int64) string {
	if len(ids) == 0 {
		return ""
	}
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			parts = append(parts, strconv.FormatInt(id, 10))
		}
	}
	return strings.Join(parts, ",")
}

func (s *Server) feverUnreadItemIDs(ctx context.Context) (string, error) {
	if s.db != nil && s.db.Enabled() {
		// Keep the metadata index warm even when a client asks for unread state
		// before it asks for ?items. Existing durable state remains usable if an
		// upstream source is temporarily unavailable, so indexing is best-effort.
		_, _ = s.loadItems(ctx)
		ids, err := s.db.UnreadItemIDs(ctx)
		if err != nil {
			return "", err
		}
		return joinFeverIDs(ids), nil
	}
	items, err := s.loadItems(ctx)
	if err != nil {
		return "", err
	}
	ids := make([]int64, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return joinFeverIDs(ids), nil
}

func (s *Server) feverSavedItemIDs(ctx context.Context) (string, error) {
	if s.db == nil || !s.db.Enabled() {
		return "", nil
	}
	ids, err := s.db.SavedItemIDs(ctx)
	if err != nil {
		return "", err
	}
	return joinFeverIDs(ids), nil
}

// applyFeverMark applies Fever write semantics and returns which state list
// should be included in the response: "unread", "saved", or "".
func (s *Server) applyFeverMark(ctx context.Context, form url.Values) (string, error) {
	mark := strings.ToLower(strings.TrimSpace(form.Get("mark")))
	as := strings.ToLower(strings.TrimSpace(form.Get("as")))
	id, err := strconv.ParseInt(strings.TrimSpace(form.Get("id")), 10, 64)
	if err != nil || mark == "" || as == "" {
		return "", nil
	}
	if s.db == nil || !s.db.Enabled() {
		switch as {
		case "read", "unread":
			return "unread", nil
		case "saved", "unsaved":
			return "saved", nil
		default:
			return "", nil
		}
	}

	switch mark {
	case "item":
		switch as {
		case "read", "unread":
			changed, err := s.db.SetItemReadByID(ctx, id, as == "read")
			if err != nil {
				return "", err
			}
			if !changed {
				// Migration compatibility: a client may mark a generic-feed item
				// cached before FeverBridge started indexing every source.
				_, _ = s.loadItems(ctx)
				_, err = s.db.SetItemReadByID(ctx, id, as == "read")
				if err != nil {
					return "", err
				}
			}
			return "unread", nil
		case "saved", "unsaved":
			changed, err := s.db.SetItemSavedByID(ctx, id, as == "saved")
			if err != nil {
				return "", err
			}
			if !changed {
				_, _ = s.loadItems(ctx)
				_, err = s.db.SetItemSavedByID(ctx, id, as == "saved")
				if err != nil {
					return "", err
				}
			}
			return "saved", nil
		}
	case "feed", "group":
		if as != "read" {
			return "", nil
		}
		beforeUnix, err := strconv.ParseInt(strings.TrimSpace(form.Get("before")), 10, 64)
		if err != nil || beforeUnix <= 0 {
			return "unread", nil
		}
		sourceIDs := s.feverSourceIDs(mark, id)
		if err := s.db.MarkSourcesReadBefore(ctx, sourceIDs, time.Unix(beforeUnix, 0).UTC()); err != nil {
			return "", err
		}
		return "unread", nil
	}
	return "", nil
}

func (s *Server) feverSourceIDs(mark string, id int64) []string {
	cfg := s.catalog.Config()
	if mark == "feed" {
		for _, src := range cfg.Sources {
			if feed.StableFeedID(src.ID) == id {
				return []string{src.ID}
			}
		}
		return nil
	}
	if mark != "group" {
		return nil
	}
	if id == -1 {
		// FeverBridge currently exposes every feed as is_spark=0.
		return nil
	}
	out := make([]string, 0, len(cfg.Sources))
	for _, src := range cfg.Sources {
		if id == 0 || feed.StableGroupID(src.Group) == id {
			out = append(out, src.ID)
		}
	}
	sort.Strings(out)
	return out
}

func feverStateError(kind string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("Fever %s state: %w", kind, err)
}
