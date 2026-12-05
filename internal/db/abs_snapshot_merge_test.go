package db

import (
	"testing"
)

// TestMergeABSSnapshotMetadata pins the snapshot merge rule used when one run
// records the same entity twice: the first "before" image wins, every other
// key takes the newer value.
func TestMergeABSSnapshotMetadata(t *testing.T) {
	t.Parallel()
	if got := mergeABSSnapshotMetadata(nil, map[string]any{"a": 1}); got["a"] != 1 {
		t.Errorf("empty existing = %v", got)
	}
	if got := mergeABSSnapshotMetadata(map[string]any{"a": 1}, nil); got["a"] != 1 {
		t.Errorf("empty incoming = %v", got)
	}
	got := mergeABSSnapshotMetadata(
		map[string]any{"before": "old", "after": "old"},
		map[string]any{"before": "new", "after": "new", "extra": true},
	)
	if got["before"] != "old" || got["after"] != "new" || got["extra"] != true {
		t.Errorf("merge = %v, want before kept, after and extra replaced", got)
	}

	merged := mergeABSRunEntityMetadata(
		`{"snapshot":{"before":"b1","after":"a1"},"data":{"x":1},"note":"first"}`,
		`{"snapshot":{"before":"b2","after":"a2"},"data":{"y":2},"note":"second"}`,
	)
	m := decodeJSONMap(merged)
	snap := asJSONMap(m["snapshot"])
	data := asJSONMap(m["data"])
	if snap["before"] != "b1" || snap["after"] != "a2" || data["x"] == nil || data["y"] == nil || m["note"] != "second" {
		t.Errorf("mergeABSRunEntityMetadata = %s", merged)
	}
	if got := mergeABSRunEntityMetadata(`{"a":1}`, ""); got != `{"a":1}` {
		t.Errorf("empty incoming = %s, want existing", got)
	}
	if got := mergeABSRunEntityMetadata("", "{}"); got != "{}" {
		t.Errorf("both empty = %s, want {}", got)
	}
	if got := mergeABSRunEntityMetadata("not json", `{"b":2}`); got != `{"b":2}` {
		t.Errorf("corrupt existing = %s, want the incoming map", got)
	}
	if asJSONMap("string") != nil || asJSONMap(nil) != nil {
		t.Error("asJSONMap should return nil for non-map values")
	}
	if got := encodeJSONMap(map[string]any{"f": func() {}}); got != "{}" {
		t.Errorf("encodeJSONMap(unmarshalable) = %s, want {}", got)
	}
}
