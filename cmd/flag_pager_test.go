package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kballard/go-shellquote"
	"github.com/stern/stern/stern"
	"k8s.io/cli-runtime/pkg/genericclioptions"
)

// helperPagerEnv selects what TestHelperPager does when the test binary is
// started as a pager by helperPager.
const helperPagerEnv = "STERN_TEST_HELPER_PAGER"

// helperPager returns a pager command that runs this test binary as the
// pager, so that the tests do not depend on commands such as cat and true,
// which are not available on Windows. mode is "cat" to copy stdin to stdout,
// or "exit" to exit immediately without reading stdin.
func helperPager(t *testing.T, mode string) string {
	t.Helper()
	// The pager inherits the environment through pagerEnviron.
	t.Setenv(helperPagerEnv, mode)
	// Quote the path, since startPager splits the command with shellquote
	// and the path contains backslashes on Windows.
	return shellquote.Join(os.Args[0], "-test.run=^TestHelperPager$")
}

// TestHelperPager is not a real test. It acts as the pager when the test
// binary is started by helperPager, and does nothing otherwise.
func TestHelperPager(t *testing.T) {
	switch os.Getenv(helperPagerEnv) {
	case "cat":
		_, _ = io.Copy(os.Stdout, os.Stdin)
	case "exit":
	default:
		return
	}
	os.Exit(0)
}

func TestStartPager(t *testing.T) {
	streams, _, out, _ := genericclioptions.NewTestIOStreams()
	o := NewOptions(streams)
	o.pager = helperPager(t, "cat")

	config := &stern.Config{Out: o.Out, ErrOut: o.ErrOut}

	_, cancel := context.WithCancel(context.Background())
	defer cancel()

	closePager, err := o.startPager(cancel, config)
	if err != nil {
		t.Fatal(err)
	}

	if config.Out == o.Out {
		t.Error("expected config.Out to be replaced with a pipe to the pager")
	}

	fmt.Fprintln(config.Out, "log line for the pager")
	closePager()

	if !strings.Contains(out.String(), "log line for the pager") {
		t.Errorf("expected the output to be piped through the pager, but got %q", out.String())
	}
}

func TestStartPagerCancelsContextWhenPagerExits(t *testing.T) {
	streams := genericclioptions.NewTestIOStreamsDiscard()
	o := NewOptions(streams)
	// The pager exits immediately without reading its stdin
	o.pager = helperPager(t, "exit")

	config := &stern.Config{Out: o.Out, ErrOut: o.ErrOut}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	closePager, err := o.startPager(cancel, config)
	if err != nil {
		t.Fatal(err)
	}
	defer closePager()

	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Error("expected the context to be canceled when the pager exits")
	}
}

func TestStartPagerError(t *testing.T) {
	tests := []struct {
		name  string
		pager string
	}{
		{"unterminated quote", "less '-R"},
		{"empty command", "  "},
		{"command not found", "stern-no-such-pager-command"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			streams := genericclioptions.NewTestIOStreamsDiscard()
			o := NewOptions(streams)
			o.pager = tt.pager

			config := &stern.Config{Out: o.Out, ErrOut: o.ErrOut}

			if _, err := o.startPager(func() {}, config); err == nil {
				t.Error("expected an error, but got none")
			}
		})
	}
}

func TestPagerEnviron(t *testing.T) {
	// t.Setenv registers the restoration of the original values
	// even though the variables are unset later.
	t.Setenv("LESS", "placeholder")
	t.Setenv("LV", "placeholder")

	t.Run("defaults are set when LESS and LV are unset", func(t *testing.T) {
		os.Unsetenv("LESS")
		os.Unsetenv("LV")

		environ := pagerEnviron()
		for _, expected := range []string{"LESS=FRX", "LV=-c"} {
			if !slices.Contains(environ, expected) {
				t.Errorf("expected the environment to contain %q, but got %v", expected, environ)
			}
		}
	})

	t.Run("existing LESS and LV are respected", func(t *testing.T) {
		os.Setenv("LESS", "R")
		os.Setenv("LV", "")

		environ := pagerEnviron()
		for _, unexpected := range []string{"LESS=FRX", "LV=-c"} {
			if slices.Contains(environ, unexpected) {
				t.Errorf("expected the environment not to contain %q, but got %v", unexpected, environ)
			}
		}
		if !slices.Contains(environ, "LESS=R") {
			t.Errorf("expected the environment to contain %q, but got %v", "LESS=R", environ)
		}
	})
}

func TestIsTerminal(t *testing.T) {
	streams := genericclioptions.NewTestIOStreamsDiscard()
	if isTerminal(streams.Out) {
		t.Error("expected false for a non-file writer")
	}

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	if isTerminal(devNull) {
		t.Error("expected false for a non-terminal file")
	}
}
