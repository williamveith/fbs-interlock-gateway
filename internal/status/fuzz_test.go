package status

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func FuzzStatusRevisionOrdering(f *testing.F) {
	f.Add([]byte{0, 0, 1, 0, 1, 0, 0, 0, 2, 0, 0, 0, 1})
	f.Add([]byte{1, 2, 1, 3, 2, 1, 3, 3, 2, 4, 4, 3})
	f.Add([]byte{})
	f.Add([]byte{255, 255, 255, 255, 255, 255, 255})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 2048 {
			t.Skip()
		}
		safeOutput := len(data) > 0 && data[0]&1 != 0
		cfg := config.Config{Tools: []config.Tool{
			{InterlockName: "TOOL-A", IP: "192.0.2.10", Port: 8081, SwitchID: 0, Enabled: true},
			{InterlockName: "TOOL-B", IP: "192.0.2.11", Protocol: "https", Port: 8082, SwitchID: 1, Enabled: false},
		}}
		store := New(cfg, safeOutput)
		expected := []ToolStatus{
			{InterlockName: "TOOL-A", IP: "192.0.2.10", Protocol: "http", Port: 8081, SwitchID: 0, Enabled: true, OutputSource: NotObserved, Output: safeOutput, Error: notYetRefreshedError},
			{InterlockName: "TOOL-B", IP: "192.0.2.11", Protocol: "https", Port: 8082, SwitchID: 1, Enabled: false, OutputSource: Disabled},
		}
		indexByPort := map[int]int{8081: 0, 8082: 1}

		for i := 1; i+3 < len(data); i += 4 {
			port := 8081 + int(data[i]%3)
			operation := data[i+1] % 4
			revision := uint64(data[i+2])
			value := data[i+3]&1 != 0
			idx, exists := indexByPort[port]
			if !exists {
				idx = len(expected)
				indexByPort[port] = idx
				expected = append(expected, ToolStatus{InterlockName: "TOOL-C", IP: "192.0.2.12", Protocol: "http", Port: port, SwitchID: 2, Enabled: true})
			}

			tool := config.Tool{InterlockName: expected[idx].InterlockName, IP: expected[idx].IP, Protocol: expected[idx].Protocol, Port: port, SwitchID: expected[idx].SwitchID, Enabled: expected[idx].Enabled}
			want := ToolStatus{InterlockName: tool.InterlockName, IP: tool.IP, Protocol: tool.Protocol, Port: port, SwitchID: tool.SwitchID, Enabled: tool.Enabled, revision: revision}
			switch operation {
			case 0: // Device reported a status successfully.
				store.RecordSuccess(tool, value, revision)
				want.OutputSource = Observed
				want.Connected = true
				want.Output = value
			case 1: // Device failed; safe state is a reported fallback only.
				store.RecordFailure(tool, value, errors.New("unreachable"), revision)
				want.Output = value
				want.Error = "unreachable"
				want.OutputSource = Fallback
			case 2: // Admin recorded an independent status refresh.
				want.Connected = true
				want.Output = value
				want.OutputSource = Observed
				store.Record(want, revision)
			case 3:
				store.RecordAcknowledgment(tool, value, revision)
				want.Connected = true
				want.Output = value
				want.OutputSource = Acknowledged
			}
			if revision >= expected[idx].revision {
				expected[idx] = want
			}
		}
		rows := store.Snapshot()
		if len(rows) != len(expected) {
			t.Fatalf("snapshot length = %d, want %d", len(rows), len(expected))
		}
		for i, want := range expected {
			placeholder := want.OutputSource == Disabled || want.OutputSource == NotObserved
			if rows[i].UpdatedAt.IsZero() != placeholder {
				t.Fatalf("unexpected timestamp for %s", want.OutputSource)
			}
			// Compare the state model independently of the wall clock.
			expected[i].UpdatedAt = rows[i].UpdatedAt
		}
		if !reflect.DeepEqual(rows, expected) {
			t.Fatalf("out-of-order revisions changed state:\ngot %#v\nwant %#v", rows, expected)
		}
		// Snapshot must not leak mutable references or the internal revision.
		if len(rows) > 0 {
			rows[0].Error = "tampered"
			rows[0].Output = !rows[0].Output
			if !reflect.DeepEqual(store.Snapshot(), expected) {
				t.Fatal("mutating Snapshot changed the store")
			}
		}
		encoded, err := json.Marshal(store.Snapshot())
		if err != nil {
			t.Fatal(err)
		}
		var decoded []map[string]any
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		for _, row := range decoded {
			if _, ok := row["revision"]; ok {
				t.Fatal("internal revision was serialized to admin clients")
			}
		}
	})
}
