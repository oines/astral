package harness

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oines/astral/host/schema"
)

func TestComputerInstructionsFollowSelection(t *testing.T) {
	f := newFixture(t, 2, func(context.Context, int, map[string]any) any { return textReply("done") })
	first, second := f.daemons[0].Credentials.ComputerID, f.daemons[1].Credentials.ComputerID
	dir, other := t.TempDir(), t.TempDir()
	writeEnvironmentFile(t, filepath.Join(dir, "AGENTS.md"), "private-project")
	writeEnvironmentFile(t, filepath.Join(other, "AGENTS.md"), "personal-project")
	f.service.options.DescribeComputer = func(_ context.Context, scope schema.ComputerScope) (schema.ComputerEnvironment, error) {
		if scope.ComputerID != first {
			return schema.ComputerEnvironment{}, nil
		}
		return schema.ComputerEnvironment{DefaultCWD: dir, Instructions: "use-this-device-only", Discovery: &schema.DiscoveryOptions{}}, nil
	}
	for _, step := range []struct{ id, cwd, want, absent string }{
		{first, "", "use-this-device-only", "private-project"},
		{second, other, "personal-project", "use-this-device-only"},
		{first, "", "use-this-device-only", "personal-project"},
	} {
		if err := f.service.SelectComputer(f.ctx, f.session.ID, step.id, step.cwd); err != nil {
			t.Fatal(err)
		}
		entries := environmentEntries(t, f, f.session.ID)
		snapshot := entries[len(entries)-1].Message.Content[0].Text
		if !strings.Contains(snapshot, step.want) || strings.Contains(snapshot, step.absent) {
			t.Fatalf("incorrect current environment: %s", snapshot)
		}
	}
}
