package store

import (
	"testing"

	"github.com/PatchMon/PatchMon/server-source-code/internal/models"
)

func TestAutoUpdateOptedOut(t *testing.T) {
	cases := []struct {
		labels string
		want   bool
	}{
		{``, false},
		{`{}`, false},
		{`{"patchmon.auto-update": "false"}`, true},
		{`{"patchmon.auto-update": " FALSE "}`, true},
		{`{"patchmon.auto-update": "0"}`, true},
		{`{"patchmon.auto-update": "no"}`, true},
		{`{"patchmon.auto-update": "off"}`, true},
		{`{"patchmon.auto-update": "true"}`, false},
		{`{"com.centurylinklabs.watchtower.enable": "false"}`, false},
		{`not json`, false},
	}
	for _, c := range cases {
		if got := autoUpdateOptedOut(models.JSON(c.labels)); got != c.want {
			t.Errorf("%s: got %v, want %v", c.labels, got, c.want)
		}
	}
}
