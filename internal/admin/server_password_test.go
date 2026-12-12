package admin

import (
	"testing"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func TestAdminPasswordInheritanceOnPortReuse(t *testing.T) {
	oldPassword := "0123456789abcdef0123456789abcdef"
	newPassword := "fedcba9876543210fedcba9876543210"
	blankPassword := "  "

	current := config.Config{Tools: []config.Tool{
		{InterlockName: "Existing", Port: 8081, Password: &oldPassword},
	}}

	tests := []struct {
		name  string
		tools []adminToolRequest
		want  []*string
	}{
		{
			name: "new tool follows moved tool",
			tools: []adminToolRequest{
				{InterlockName: "Existing", Port: 8083},
				{InterlockName: "New", Port: 8081},
			},
			want: []*string{&oldPassword, nil},
		},
		{
			name: "new tool precedes moved tool",
			tools: []adminToolRequest{
				{InterlockName: "New", Port: 8081},
				{InterlockName: " EXISTING ", Port: 8083},
			},
			want: []*string{nil, &oldPassword},
		},
		{
			name: "moved tool explicitly clears password",
			tools: []adminToolRequest{
				{InterlockName: "New", Port: 8081},
				{InterlockName: "Existing", Port: 8083, ClearPassword: true},
			},
			want: []*string{nil, nil},
		},
		{
			name: "moved tool explicitly replaces password",
			tools: []adminToolRequest{
				{InterlockName: "Existing", Port: 8083, Password: &newPassword},
				{InterlockName: "New", Port: 8081},
			},
			want: []*string{&newPassword, nil},
		},
		{
			name: "new tool explicitly supplies password",
			tools: []adminToolRequest{
				{InterlockName: "New", Port: 8081, Password: &newPassword},
				{InterlockName: "Existing", Port: 8083},
			},
			want: []*string{&newPassword, &oldPassword},
		},
		{
			name: "blank password does not inherit from moved tool",
			tools: []adminToolRequest{
				{InterlockName: "New", Port: 8081, Password: &blankPassword},
				{InterlockName: "Existing", Port: 8083},
			},
			want: []*string{nil, &oldPassword},
		},
		{
			name: "rename on same port preserves password",
			tools: []adminToolRequest{
				{InterlockName: "Renamed", Port: 8081},
			},
			want: []*string{&oldPassword},
		},
		{
			name: "rename on same port with explicit clear",
			tools: []adminToolRequest{
				{InterlockName: "Renamed", Port: 8081, ClearPassword: true},
			},
			want: []*string{nil},
		},
		{
			name: "clear overrides supplied password",
			tools: []adminToolRequest{
				{InterlockName: "Existing", Port: 8081, ClearPassword: true, Password: &newPassword},
			},
			want: []*string{nil},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			updated := buildUpdatedConfig(current, adminConfigRequest{Tools: tc.tools})
			if len(updated.Tools) != len(tc.want) {
				t.Fatalf("tool count = %d, want %d", len(updated.Tools), len(tc.want))
			}
			for i, want := range tc.want {
				got := updated.Tools[i].Password
				if want == nil {
					if got != nil {
						t.Errorf("tool %d unexpectedly inherited a password", i)
					}
					continue
				}
				if got == nil || *got != *want {
					t.Errorf("tool %d did not retain the expected password", i)
				} else if got == want {
					t.Errorf("tool %d password aliases source pointer", i)
				}
			}
		})
	}
}
