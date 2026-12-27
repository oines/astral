package harness

import (
	"context"
	"strings"
	"testing"

	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/computers"
)

func TestPromptAssemblyMatchesExposedCapabilities(t *testing.T) {
	s := &Service{options: Options{Services: FullServices()}, Hub: &computers.Hub{}}
	r := &runtime{service: s}
	if r.activeInstructions(false) != webSystemPrompt || r.activeInstructions(true) != imSystemPrompt {
		t.Fatal("standalone prompt changed")
	}
	s.options.DescribeComputer = func(context.Context, schema.ComputerScope) (schema.ComputerEnvironment, error) {
		return schema.ComputerEnvironment{}, nil
	}
	s.options.Services.Channels = false
	hosted := r.activeInstructions(false)
	if !strings.Contains(hosted, selectedEnvironmentInstructions) || strings.Contains(hosted, defaultDiscoveryInstructions) ||
		!strings.Contains(hosted, controlInstruction) || strings.Contains(hosted, "send_message") || !strings.HasSuffix(hosted, webFileInstructions) {
		t.Fatalf("unexpected hosted prompt: %s", hosted)
	}
	r.application.OmitSubagents = true
	r.application.OmitComputerInstructions = true
	prefix := identityInstruction + "\n" + environmentInstructions
	if got := r.activeInstructions(false); got != prefix+webReplyInstructions {
		t.Fatalf("unexpected minimal Web prompt: %s", got)
	}
	s.options.Services.Channels = true
	if got := r.activeInstructions(true); got != prefix+imReplyInstructions {
		t.Fatalf("unexpected minimal IM prompt: %s", got)
	}
}
