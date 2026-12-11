package workflows

import (
	"testing"
	"time"
)

func TestStepTimeoutResolution(t *testing.T) {
	s := &Service{}
	if d := s.stepTimeout(Step{}, ""); d != DefaultStepTimeout {
		t.Fatalf("default = %s", d)
	}
	if d := s.stepTimeout(Step{Timeout: "0"}, ""); d != DefaultStepTimeout {
		t.Fatalf(`"0" = %s, want the default`, d)
	}
	if d := s.stepTimeout(Step{}, "1h"); d != time.Hour {
		t.Fatalf("group = %s", d)
	}
	if d := s.stepTimeout(Step{Timeout: "5m"}, "1h"); d != 5*time.Minute {
		t.Fatalf("own = %s", d)
	}
	s.defTimeout = 2 * time.Hour // Config.StepTimeout
	if d := s.stepTimeout(Step{}, ""); d != 2*time.Hour {
		t.Fatalf("configured default = %s", d)
	}
}
