package app

import (
	"net/url"
	"testing"

	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

func TestFilterFeverItemsMaxIDZeroReturnsLatest50(t *testing.T) {
	items := makeSequentialItems(1, 80)
	got := filterFeverItems(items, url.Values{"max_id": {"0"}})
	if len(got) != 50 || got[0].ID != 31 || got[len(got)-1].ID != 80 {
		t.Fatalf("got len=%d range=%d..%d, want 50 items 31..80", len(got), got[0].ID, got[len(got)-1].ID)
	}
}

func TestFilterFeverItemsSinceIDPagesForward(t *testing.T) {
	items := makeSequentialItems(1, 100)
	got := filterFeverItems(items, url.Values{"since_id": {"20"}})
	if len(got) != 50 || got[0].ID != 21 || got[len(got)-1].ID != 70 {
		t.Fatalf("got len=%d range=%d..%d, want 50 items 21..70", len(got), got[0].ID, got[len(got)-1].ID)
	}
}

func TestFilterFeverItemsMaxIDPagesBackward(t *testing.T) {
	items := makeSequentialItems(1, 100)
	got := filterFeverItems(items, url.Values{"max_id": {"81"}})
	if len(got) != 50 || got[0].ID != 31 || got[len(got)-1].ID != 80 {
		t.Fatalf("got len=%d range=%d..%d, want 50 items 31..80", len(got), got[0].ID, got[len(got)-1].ID)
	}
}

func TestFilterFeverItemsWithIDsIsCappedAt50(t *testing.T) {
	items := makeSequentialItems(1, 80)
	values := url.Values{}
	ids := ""
	for i := 1; i <= 60; i++ {
		if ids != "" {
			ids += ","
		}
		ids += stringID(int64(i))
	}
	values.Set("with_ids", ids)
	got := filterFeverItems(items, values)
	if len(got) != 50 || got[0].ID != 1 || got[len(got)-1].ID != 50 {
		t.Fatalf("got len=%d range=%d..%d, want first requested 50 ids", len(got), got[0].ID, got[len(got)-1].ID)
	}
}

func makeSequentialItems(first, last int64) []feed.Item {
	items := make([]feed.Item, 0, last-first+1)
	for id := first; id <= last; id++ {
		items = append(items, feed.Item{ID: id})
	}
	return items
}

func stringID(id int64) string {
	const digits = "0123456789"
	if id == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for id > 0 {
		i--
		buf[i] = digits[id%10]
		id /= 10
	}
	return string(buf[i:])
}
