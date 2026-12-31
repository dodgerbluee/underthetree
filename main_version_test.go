package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestNextVersion(t *testing.T) {
	wanted, err := os.ReadFile("VERSION")
	if os.IsNotExist(err) {
		t.Skip("the Docker build leaves out the release files")
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ tags, want string }{
		{"", strings.TrimSpace(string(wanted))},
		{"v0.0.9\nv0.0.10\n", strings.TrimSpace(string(wanted))},
		{"v99.9.0\nv99.10.2\nnightly\nv99.10.3-rc1\n", "99.10.3"},
		{"0a1b2c\trefs/tags/v99.1.9\n0a1b2d\trefs/tags/v99.1.10\n", "99.1.11"},
	} {
		command := exec.Command("bash", "scripts/next-version.sh")
		command.Stdin = strings.NewReader(test.tags)
		got, err := command.CombinedOutput()
		if err != nil || strings.TrimSpace(string(got)) != test.want {
			t.Errorf("tags %q: got %q, %v; want %s", test.tags, got, err, test.want)
		}
	}
}
