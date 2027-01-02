package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/pflag"
	"github.com/stern/stern/stern"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	"k8s.io/utils/ptr"
)

func TestSternCommand(t *testing.T) {
	tests := []struct {
		name string
		args []string
		out  string
	}{
		{
			"Output version info with --version",
			[]string{"--version"},
			"version: dev",
		},
		{
			"Output completion code for bash with --completion=bash",
			[]string{"--completion=bash"},
			"complete -o default -F __start_stern stern",
		},
		{
			"Output completion code for PowerShell with --completion=powershell",
			[]string{"--completion=powershell"},
			"Register-ArgumentCompleter",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			streams, _, out, _ := genericiooptions.NewTestIOStreams()
			stern, err := NewSternCmd(streams)
			if err != nil {
				t.Fatal(err)
			}
			stern.SetArgs(tt.args)

			if err := stern.Execute(); err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(out.String(), tt.out) {
				t.Errorf("expected to contain %s, but actual %s", tt.out, out.String())
			}
		})
	}
}

func TestSternCommandStdinIgnoresKubeconfig(t *testing.T) {
	stdin, err := os.Open("testdata/config-tail1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	oldStdin := os.Stdin
	os.Stdin = stdin
	defer func() { os.Stdin = oldStdin }()

	streams, _, out, _ := genericiooptions.NewTestIOStreams()
	stern, err := NewSternCmd(streams)
	if err != nil {
		t.Fatal(err)
	}
	stern.SetArgs([]string{"--stdin", "--kubeconfig=testdata/kubeconfig.yaml", "--context=nope"})
	if err := stern.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "tail: 1") {
		t.Errorf("expected the line from stdin, but got %q", out.String())
	}
}

func TestSternCommandConfigBeforeComplete(t *testing.T) {
	t.Setenv("STERNCONFIG", "")
	if err := os.Unsetenv("STERNCONFIG"); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		tail int64
		err  string
	}{
		{
			"config context is checked before validation",
			[]string{"--config=testdata/config-kube-flags.yaml"},
			0,
			`context "nope" does not exist`,
		},
		{
			"context flag overrides config",
			[]string{"--config=testdata/config-kube-flags.yaml", "--context=a"},
			1,
			"One of pod-query, --selector, --field-selector, --prompt or --stdin is required",
		},
		{
			"config without context keeps tail",
			[]string{"--config=testdata/config-tail1.yaml"},
			1,
			"One of pod-query, --selector, --field-selector, --prompt or --stdin is required",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := NewSternCmd(genericiooptions.NewTestIOStreamsDiscard())
			if err != nil {
				t.Fatal(err)
			}
			cmd.SetArgs(append([]string{"--kubeconfig=testdata/kubeconfig.yaml"}, tt.args...))
			cmd.SilenceErrors = true
			cmd.SilenceUsage = true
			if err := cmd.Execute(); err == nil || err.Error() != tt.err {
				t.Fatalf("expected %q err, but got %v", tt.err, err)
			}
			if tt.tail != 0 {
				if tail, err := cmd.Flags().GetInt64("tail"); err != nil || tail != tt.tail {
					t.Errorf("expected %d for tail, but got %d, %v", tt.tail, tail, err)
				}
			}
		})
	}
}

func TestOptionsOverrideFlagSetDefaultFromConfigEnv(t *testing.T) {
	t.Setenv("STERNCONFIG", "")
	if err := os.Unsetenv("STERNCONFIG"); err != nil {
		t.Fatal(err)
	}
	streams := genericiooptions.NewTestIOStreamsDiscard()

	tests := []struct {
		name                   string
		env                    map[string]string
		args                   []string
		expectedConfigFilePath string
	}{
		{
			name:                   "No environment variables",
			env:                    map[string]string{},
			args:                   []string{},
			expectedConfigFilePath: defaultConfigFilePath,
		},
		{
			name: "Set STERNCONFIG env to ./config.yaml",
			env: map[string]string{
				"STERNCONFIG": "./config.yaml",
			},
			args:                   []string{},
			expectedConfigFilePath: "./config.yaml",
		},
		{
			name: "--config takes precedence over STERNCONFIG env",
			env: map[string]string{
				"STERNCONFIG": "./config.yaml",
			},
			args:                   []string{"--config=./other.yaml"},
			expectedConfigFilePath: "./other.yaml",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			o := NewOptions(streams)
			fs := pflag.NewFlagSet("", pflag.ContinueOnError)
			o.AddFlags(fs)
			if err := fs.Parse(tt.args); err != nil {
				t.Fatal(err)
			}
			_ = o.overrideFlagSetDefaultFromConfig(fs)

			if tt.expectedConfigFilePath != o.configFilePath {
				t.Errorf("expected %s for configFilePath, but got %s", tt.expectedConfigFilePath, o.configFilePath)
			}
		})
	}
}

func TestOptionsValidate(t *testing.T) {
	streams := genericiooptions.NewTestIOStreamsDiscard()

	tests := []struct {
		name string
		o    *options
		err  string
	}{
		{
			"No required options",
			NewOptions(streams),
			"One of pod-query, --selector, --field-selector, --prompt or --stdin is required",
		},
		{
			"Specify both selector and resource",
			func() *options {
				o := NewOptions(streams)
				o.selector = "app=nginx"
				o.resource = "deployment/nginx"

				return o
			}(),
			"--selector and the <resource>/<name> query cannot be set at the same time",
		},
		{
			"Specify both --no-follow and --tail=0",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.noFollow = true
				o.tail = 0

				return o
			}(),
			"--no-follow cannot be used with --tail=0",
		},
		{
			"Specify --condition without --tail=0 and no --no-follow",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.condition = "ready=false"

				return o
			}(),
			"--condition is currently only supported with --tail=0 or --no-follow",
		},
		{
			"Specify --condition without --no-follow and no --tail=0",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.condition = "ready=false"

				return o
			}(),
			"--condition is currently only supported with --tail=0 or --no-follow",
		},
		{
			"Specify --since=0s",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.since = 0

				return o
			}(),
			"",
		},
		{
			"Specify --since shorter than a second",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.since = 500 * time.Millisecond

				return o
			}(),
			"--since must be 0s or at least 1s",
		},
		{
			"Specify negative --since",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.since = -time.Hour

				return o
			}(),
			"--since must be 0s or at least 1s",
		},
		{
			"Specify --since=1s",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.since = time.Second

				return o
			}(),
			"",
		},
		{
			"Specify --since=0s with --stdin",
			func() *options {
				o := NewOptions(streams)
				o.stdin = true
				o.since = 0

				return o
			}(),
			"",
		},
		{
			"Use prompt",
			func() *options {
				o := NewOptions(streams)
				o.prompt = true

				return o
			}(),
			"",
		},
		{
			"Specify pod-query",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."

				return o
			}(),
			"",
		},
		{
			"Specify selector",
			func() *options {
				o := NewOptions(streams)
				o.selector = "app=nginx"

				return o
			}(),
			"",
		},
		{
			"Specify fieldSelector",
			func() *options {
				o := NewOptions(streams)
				o.fieldSelector = "spec.nodeName=kind-kind"

				return o
			}(),
			"",
		},
		{
			"Negative --after-context",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.afterContext = -1

				return o
			}(),
			"--after-context must be 0 or greater",
		},
		{
			"Negative --before-context",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.beforeContext = -1

				return o
			}(),
			"--before-context must be 0 or greater",
		},
		{
			"Negative --context-lines",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "."
				o.contextLines = -1

				return o
			}(),
			"--context-lines must be 0 or greater",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.o.Validate()
			if err == nil {
				if tt.err != "" {
					t.Errorf("expected %q err, but actual no err", tt.err)
				}
			} else {
				if tt.err != err.Error() {
					t.Errorf("expected %q err, but actual %q", tt.err, err)
				}
			}
		})
	}
}

func TestOptionsGenerateTemplate(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	streams := genericiooptions.NewTestIOStreamsDiscard()

	tests := []struct {
		name      string
		o         *options
		message   string
		want      string
		wantError bool
	}{
		{
			"output=default",
			func() *options {
				o := NewOptions(streams)
				o.output = "default"

				return o
			}(),
			"default message",
			"pod1 container1 default message\n",
			false,
		},
		{
			"output=default+allNamespaces",
			func() *options {
				o := NewOptions(streams)
				o.output = "default"
				o.allNamespaces = true

				return o
			}(),
			"default message",
			"ns1 pod1 container1 default message\n",
			false,
		},
		{
			"output=default+multipleNamespaces",
			func() *options {
				o := NewOptions(streams)
				o.output = "default"
				o.namespaces = []string{"ns1", "ns2"}

				return o
			}(),
			"default message",
			"ns1 pod1 container1 default message\n",
			false,
		},
		{
			"output=default+duplicateNamespaces",
			func() *options {
				o := NewOptions(streams)
				o.output = "default"
				o.namespaces = []string{"ns1", "ns1"}

				return o
			}(),
			"default message",
			"pod1 container1 default message\n",
			false,
		},
		{
			"output=raw",
			func() *options {
				o := NewOptions(streams)
				o.output = "raw"

				return o
			}(),
			"raw message",
			"raw message\n",
			false,
		},
		{
			"output=json",
			func() *options {
				o := NewOptions(streams)
				o.output = "json"

				return o
			}(),
			"json message",
			`{"message":"json message","nodeName":"node1","namespace":"ns1","podName":"pod1","containerName":"container1","labels":{"app":"nginx","env":"prod"},"annotations":{"version":"1.23.4"}}
`,
			false,
		},
		{
			"output=json keeps <, > and & as written",
			func() *options {
				o := NewOptions(streams)
				o.output = "json"

				return o
			}(),
			"a < b && c > d",
			`{"message":"a < b && c > d","nodeName":"node1","namespace":"ns1","podName":"pod1","containerName":"container1","labels":{"app":"nginx","env":"prod"},"annotations":{"version":"1.23.4"}}
`,
			false,
		},
		{
			"output=extjson",
			func() *options {
				o := NewOptions(streams)
				o.output = "extjson"

				return o
			}(),
			`{"msg":"extjson message"}`,
			`{"pod":"pod1","container":"container1","message":{"msg":"extjson message"}}
`,
			false,
		},
		{
			"output=extjson+timestamps",
			func() *options {
				o := NewOptions(streams)
				o.output = "extjson"
				o.timestamps = "default"

				return o
			}(),
			`{"msg":"extjson message"}`,
			`{"pod":"pod1","container":"container1","timestamp":"2026-01-02T03:04:05.000000000Z","message":{"msg":"extjson message"}}
`,
			false,
		},
		{
			"output=extjson+allNamespaces",
			func() *options {
				o := NewOptions(streams)
				o.output = "extjson"
				o.allNamespaces = true

				return o
			}(),
			`{"msg":"extjson message"}`,
			`{"namespace":"ns1","pod":"pod1","container":"container1","message":{"msg":"extjson message"}}
`,
			false,
		},
		{
			"output=extjson+multipleNamespaces",
			func() *options {
				o := NewOptions(streams)
				o.output = "extjson"
				o.namespaces = []string{"ns1", "ns2"}

				return o
			}(),
			`{"msg":"extjson message"}`,
			`{"namespace":"ns1","pod":"pod1","container":"container1","message":{"msg":"extjson message"}}
`,
			false,
		},
		{
			"output=extjson+color",
			func() *options {
				o := NewOptions(streams)
				o.output = "extjson"
				o.allNamespaces = true
				o.color = "always"

				return o
			}(),
			`{"msg":"extjson message"}`,
			"{\"namespace\":\"\x1b[31mns1\x1b[0m\",\"pod\":\"\x1b[31mpod1\x1b[0m\",\"container\":\"\x1b[34mcontainer1\x1b[0m\",\"message\":{\"msg\":\"extjson message\"}}\n",
			false,
		},
		{
			"output=extjson+escape in json message",
			func() *options {
				o := NewOptions(streams)
				o.output = "extjson"

				return o
			}(),
			`{"msg":"\u001b[32mok\u001b[0m"}`,
			"{\"pod\":\"pod1\",\"container\":\"container1\",\"message\":{\"msg\":\"\x1b[32mok\x1b[0m\"}}\n",
			false,
		},
		{
			"output=extjson+escape in text message",
			func() *options {
				o := NewOptions(streams)
				o.output = "extjson"

				return o
			}(),
			"\x1b[31mred\x1b[0m text",
			"{\"pod\":\"pod1\",\"container\":\"container1\",\"message\":\"\x1b[31mred\x1b[0m text\"}\n",
			false,
		},
		{
			"output=extjson+literal u001b in text message",
			func() *options {
				o := NewOptions(streams)
				o.output = "extjson"

				return o
			}(),
			`payload={"color":"\u001b[31m"}`,
			`{"pod":"pod1","container":"container1","message":"payload={\"color\":\"\\u001b[31m\"}"}
`,
			false,
		},
		{
			"output=extjson+escaped backslash in json message",
			func() *options {
				o := NewOptions(streams)
				o.output = "extjson"

				return o
			}(),
			`{"msg":"\\u001b stays, \\\u001b[0m resets"}`,
			"{\"pod\":\"pod1\",\"container\":\"container1\",\"message\":{\"msg\":\"\\\\u001b stays, \\\\\x1b[0m resets\"}}\n",
			false,
		},
		{
			"output=ppextjson+literal u001b in text message",
			func() *options {
				o := NewOptions(streams)
				o.output = "ppextjson"

				return o
			}(),
			`payload={"color":"\u001b[31m"}`,
			`{
  "pod": "pod1",
  "container": "container1",
  "message": "payload={\"color\":\"\\u001b[31m\"}"
}
`,
			false,
		},
		{
			"output=ppextjson",
			func() *options {
				o := NewOptions(streams)
				o.output = "ppextjson"

				return o
			}(),
			`{"msg":"ppextjson message"}`,
			`{
  "pod": "pod1",
  "container": "container1",
  "message": {
    "msg": "ppextjson message"
  }
}
`,
			false,
		},
		{
			"output=ppextjson+timestamps",
			func() *options {
				o := NewOptions(streams)
				o.output = "ppextjson"
				o.timestamps = "default"

				return o
			}(),
			`{"msg":"ppextjson message"}`,
			`{
  "pod": "pod1",
  "container": "container1",
  "timestamp": "2026-01-02T03:04:05.000000000Z",
  "message": {
    "msg": "ppextjson message"
  }
}
`,
			false,
		},
		{
			"output=ppextjson+allNamespaces",
			func() *options {
				o := NewOptions(streams)
				o.output = "ppextjson"
				o.allNamespaces = true

				return o
			}(),
			`{"msg":"ppextjson message"}`,
			`{
  "namespace": "ns1",
  "pod": "pod1",
  "container": "container1",
  "message": {
    "msg": "ppextjson message"
  }
}
`,
			false,
		},
		{
			"output=ppextjson+multipleNamespaces",
			func() *options {
				o := NewOptions(streams)
				o.output = "ppextjson"
				o.namespaces = []string{"ns1", "ns2"}

				return o
			}(),
			`{"msg":"ppextjson message"}`,
			`{
  "namespace": "ns1",
  "pod": "pod1",
  "container": "container1",
  "message": {
    "msg": "ppextjson message"
  }
}
`,
			false,
		},
		{
			"output=ppextjson+color",
			func() *options {
				o := NewOptions(streams)
				o.output = "ppextjson"
				o.allNamespaces = true
				o.color = "always"

				return o
			}(),
			`{"msg":"ppextjson message"}`,
			"{\n  \"namespace\": \"\x1b[31mns1\x1b[0m\",\n  \"pod\": \"\x1b[31mpod1\x1b[0m\",\n  \"container\": \"\x1b[34mcontainer1\x1b[0m\",\n  \"message\": {\n    \"msg\": \"ppextjson message\"\n  }\n}\n",
			false,
		},
		{
			"invalid output",
			func() *options {
				o := NewOptions(streams)
				o.output = "invalid"

				return o
			}(),
			"message",
			"",
			true,
		},
		{
			"template",
			func() *options {
				o := NewOptions(streams)
				o.template = "Message={{.Message}} NodeName={{.NodeName}} Namespace={{.Namespace}} PodName={{.PodName}} ContainerName={{.ContainerName}}"

				return o
			}(),
			"template message", // no new line
			"Message=template message NodeName=node1 Namespace=ns1 PodName=pod1 ContainerName=container1",
			false,
		},
		{
			"invalid template",
			func() *options {
				o := NewOptions(streams)
				o.template = "{{invalid"

				return o
			}(),
			"template message",
			"",
			true,
		},
		{
			"template-file",
			func() *options {
				o := NewOptions(streams)
				o.templateFile = "test.tpl"

				return o
			}(),
			"template message",
			"pod1 container1 template message",
			false,
		},
		{
			"template-file-json-log-ts-float",
			func() *options {
				o := NewOptions(streams)
				o.templateFile = "test.tpl"

				return o
			}(),
			`{"ts": 123, "level": "INFO", "msg": "template message"}`,
			"pod1 container1 [1970-01-01T00:02:03Z] INFO template message",
			false,
		},
		{
			"template-file-json-log-ts-str",
			func() *options {
				o := NewOptions(streams)
				o.templateFile = "test.tpl"

				return o
			}(),
			`{"ts": "1970-01-01T01:02:03+01:00", "level": "INFO", "msg": "template message"}`,
			"pod1 container1 [1970-01-01T00:02:03Z] INFO template message",
			false,
		},
		{
			"template-to-timestamp-with-timezone",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{ toTimestamp .Message "Jan 02 2006 15:04 MST" "US/Eastern" }}`
				return o
			}(),
			`2024-01-01T05:00:00`,
			`Jan 01 2024 00:00 EST`,
			false,
		},
		{
			"template-to-timestamp-without-timezone",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{ toTimestamp .Message "Jan 02 2006 15:04 MST" }}`
				return o
			}(),
			`2024-01-01T05:00:00`,
			`Jan 01 2024 05:00 UTC`,
			false,
		},
		{
			"template-to-timestamp-with-several-timezones",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{ toTimestamp .Message "15:04 MST" "US/Eastern" }}, {{ toTimestamp .Message "15:04 MST" "Asia/Tokyo" }}, {{ toTimestamp .Message "15:04 MST" }}`
				return o
			}(),
			`2024-01-01T05:00:00`,
			`00:00 EST, 14:00 JST, 05:00 UTC`,
			false,
		},
		{
			"template with specific label",
			func() *options {
				o := NewOptions(streams)
				o.template = "{{.PodName}} [{{.Labels.app}}] {{.Message}}"
				return o
			}(),
			"message with app label",
			"pod1 [nginx] message with app label",
			false,
		},
		{
			"template with specific annotation",
			func() *options {
				o := NewOptions(streams)
				o.template = "{{.PodName}} [{{.Annotations.version}}] {{.Message}}"
				return o
			}(),
			"message with version annotation",
			"pod1 [1.23.4] message with version annotation",
			false,
		},
		{
			"template with labels as json",
			func() *options {
				o := NewOptions(streams)
				o.template = "{{.PodName}} {{json .Labels}} {{.Message}}"
				return o
			}(),
			"message with json labels",
			"pod1 {\"app\":\"nginx\",\"env\":\"prod\"} message with json labels",
			false,
		},
		{
			"template with annotations as json",
			func() *options {
				o := NewOptions(streams)
				o.template = "{{.PodName}} {{json .Annotations}} {{.Message}}"
				return o
			}(),
			"message with json annotations",
			"pod1 {\"version\":\"1.23.4\"} message with json annotations",
			false,
		},
		{
			"template with missing label",
			func() *options {
				o := NewOptions(streams)
				o.template = "{{.PodName}} [{{.Labels.missing}}] {{.Message}}"
				return o
			}(),
			"message with missing label",
			"pod1 [<no value>] message with missing label",
			false,
		},
		{
			"template with missing annotation",
			func() *options {
				o := NewOptions(streams)
				o.template = "{{.PodName}} [{{.Annotations.missing}}] {{.Message}}"
				return o
			}(),
			"message with missing annotation",
			"pod1 [<no value>] message with missing annotation",
			false,
		},
		{
			"template with extractJSONParts flat key",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{extractJSONParts .Message "level"}}`
				return o
			}(),
			`{"level":"INFO"}`,
			"INFO",
			false,
		},
		{
			"template with extractJSONParts nested key",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{extractJSONParts .Message "python.levelname"}}`
				return o
			}(),
			`{"python":{"levelname":"INFO","lineno":96}}`,
			"INFO",
			false,
		},
		{
			"template with extractJSONParts multiple nested keys",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{extractJSONParts .Message "python.levelname" "python.lineno"}}`
				return o
			}(),
			`{"python":{"levelname":"INFO","lineno":96}}`,
			"INFO, 96",
			false,
		},
		{
			"template with extractJSONParts missing nested key",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{extractJSONParts .Message "python.missing"}}`
				return o
			}(),
			`{"python":{"levelname":"INFO"}}`,
			"<nil>",
			false,
		},
		{
			"template with tryExtractJSONParts nested key",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{tryExtractJSONParts .Message "python.levelname"}}`
				return o
			}(),
			`{"python":{"levelname":"INFO"}}`,
			"INFO",
			false,
		},
		{
			"template with tryExtractJSONParts on invalid json",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{tryExtractJSONParts .Message "python.levelname"}}`
				return o
			}(),
			"not json",
			"not json",
			false,
		},
		{
			"template with extractJSONParts keeps numbers as written",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{extractJSONParts .Message "bytes" "id"}}`
				return o
			}(),
			`{"bytes":5242880,"id":1234567890123456789}`,
			"5242880, 1234567890123456789",
			false,
		},
		{
			"template with tryExtractJSONParts keeps numbers as written",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{tryExtractJSONParts .Message "ts"}}`
				return o
			}(),
			`{"ts":1700000000.123}`,
			"1700000000.123",
			false,
		},
		{
			"template with tryExtractJSONParts on text after the json",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{tryExtractJSONParts .Message "level"}}`
				return o
			}(),
			`{"level":"INFO"} trailing`,
			`{"level":"INFO"} trailing`,
			false,
		},
		{
			"template with tryParseJSON keeps numbers as written",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{with $d := tryParseJSON .Message}}{{$d.id}}{{else}}not json{{end}}`
				return o
			}(),
			`{"id":1234567890123456789}`,
			"1234567890123456789",
			false,
		},
		{
			"template with tryParseJSON on text after the json",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{with $d := tryParseJSON .Message}}{{$d.level}}{{else}}not json{{end}}`
				return o
			}(),
			`{"level":"INFO"} trailing`,
			"not json",
			false,
		},
		{
			"template with prettyJSON keeps numbers as written",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{prettyJSON .Message}}`
				return o
			}(),
			`{"id":1234567890123456789}`,
			"{\n  \"id\": 1234567890123456789\n}",
			false,
		},
		{
			"template with prettyJSON keeps <, > and & as written",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{prettyJSON .Message}}`
				return o
			}(),
			`{"msg":"a < b && c > d","url":"/q?a=1&b=2"}`,
			"{\n  \"msg\": \"a < b && c > d\",\n  \"url\": \"/q?a=1&b=2\"\n}",
			false,
		},
		{
			"template with prettyJSON on parsed json keeps <, > and & as written",
			func() *options {
				o := NewOptions(streams)
				o.template = `{{prettyJSON (tryParseJSON .Message)}}`
				return o
			}(),
			`{"msg":"<b>&</b>"}`,
			"{\n  \"msg\": \"<b>&</b>\"\n}",
			false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := stern.Log{
				Message:        tt.message,
				NodeName:       "node1",
				Namespace:      "ns1",
				PodName:        "pod1",
				ContainerName:  "container1",
				Labels:         map[string]string{"app": "nginx", "env": "prod"},
				Annotations:    map[string]string{"version": "1.23.4"},
				PodColor:       color.New(color.FgRed),
				ContainerColor: color.New(color.FgBlue),
			}
			if tt.o.timestamps != "" {
				log.Timestamp = "2026-01-02T03:04:05.000000000Z"
			}
			if tt.o.color == "always" {
				log.PodColor.EnableColor()
				log.ContainerColor.EnableColor()
			}
			tmpl, err := tt.o.generateTemplate()

			if tt.wantError {
				if err == nil {
					t.Errorf("expected error, but got no error")
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			var buf bytes.Buffer
			if err := tmpl.Execute(&buf, log); err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if want, got := tt.want, buf.String(); want != got {
				t.Errorf("want %v, but got %v", want, got)
			}
		})
	}
}

// A flag written as --template-file=~/stern.tpl, or a template-file option in
// the config file, reaches stern with the tilde intact because the shell
// expands only a tilde at the start of a word.
func TestOptionsGenerateTemplateFileHomeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	if err := os.WriteFile(filepath.Join(home, "stern.tpl"), []byte("home template"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name         string
		templateFile string
		want         string
		wantError    bool
	}{
		{"home-dir", "~/stern.tpl", "home template", false},
		{"missing", "~/not-exist.tpl", "", true},
		{"other-user", "~someone/stern.tpl", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := NewOptions(genericiooptions.NewTestIOStreamsDiscard())
			o.templateFile = tt.templateFile

			tmpl, err := o.generateTemplate()
			if tt.wantError {
				if err == nil {
					t.Errorf("expected error, but got no error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			var buf bytes.Buffer
			if err := tmpl.Execute(&buf, stern.Log{}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := buf.String(); got != tt.want {
				t.Errorf("want %q, but got %q", tt.want, got)
			}
		})
	}
}

func TestExtractJSONPart(t *testing.T) {
	obj := map[string]interface{}{
		"level": "INFO",
		"python": map[string]interface{}{
			"levelname": "INFO",
			"lineno":    float64(96),
		},
		"with.dot": "literal",
	}

	tests := []struct {
		name string
		key  string
		want interface{}
	}{
		{"flat key", "level", "INFO"},
		{"nested key", "python.levelname", "INFO"},
		{"nested numeric key", "python.lineno", float64(96)},
		{"literal key containing a dot", "with.dot", "literal"},
		{"missing top-level key", "missing", nil},
		{"missing nested key", "python.missing", nil},
		{"path through a non-object value", "level.deeper", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractJSONPart(obj, tt.key); got != tt.want {
				t.Errorf("extractJSONPart(obj, %q) = %v, want %v", tt.key, got, tt.want)
			}
		})
	}
}

func TestOptionsSternConfig(t *testing.T) {
	streams := genericiooptions.NewTestIOStreamsDiscard()

	local, _ := time.LoadLocation("Local")
	utc, _ := time.LoadLocation("UTC")
	labelSelector, _ := labels.Parse("l=sel")
	fieldSelector, _ := fields.ParseSelector("f=field,spec.nodeName=node1")

	re := regexp.MustCompile

	defaultConfig := func() *stern.Config {
		return &stern.Config{
			Namespaces:            []string{},
			PodQuery:              re(""),
			ExcludePodQuery:       nil,
			Timestamps:            false,
			TimestampFormat:       "",
			Location:              local,
			ContainerQuery:        re(".*"),
			ExcludeContainerQuery: nil,
			ContainerStates:       []stern.ContainerState{stern.ALL_STATES},
			Exclude:               nil,
			Include:               nil,
			Highlight:             nil,
			InitContainers:        true,
			EphemeralContainers:   true,
			Since:                 48 * time.Hour,
			AllNamespaces:         false,
			LabelSelector:         labels.Everything(),
			FieldSelector:         fields.Everything(),
			TailLines:             nil,
			Template:              nil, // ignore when comparing
			Follow:                true,
			Resource:              "",
			OnlyLogLines:          false,
			MaxLogRequests:        50,

			Out:    streams.Out,
			ErrOut: streams.ErrOut,
		}
	}

	tests := []struct {
		name      string
		o         *options
		want      *stern.Config
		wantError bool
	}{
		{
			"default",
			NewOptions(streams),
			defaultConfig(),
			false,
		},
		{
			"change all options",
			func() *options {
				o := NewOptions(streams)
				o.namespaces = []string{"ns1", "ns2"}
				o.podQuery = "query1"
				o.excludePod = []string{"exp1", "exp2"}
				o.timestamps = "default"
				o.timezone = "UTC" // Location
				o.container = "container1"
				o.excludeContainer = []string{"exc1", "exc2"}
				o.containerStates = []string{"running", "terminated"}
				o.exclude = []string{"ex1", "ex2"}
				o.include = []string{"in1", "in2"}
				o.highlight = []string{"hi1", "hi2"}
				o.initContainers = false
				o.ephemeralContainers = false
				o.since = 1 * time.Hour
				o.allNamespaces = true
				o.selector = "l=sel"
				o.fieldSelector = "f=field"
				o.tail = 10
				o.noFollow = true // Follow = false
				o.maxLogRequests = 30
				o.resource = "res1"
				o.onlyLogLines = true
				o.node = "node1"

				return o
			}(),
			func() *stern.Config {
				c := defaultConfig()
				c.Namespaces = []string{"ns1", "ns2"}
				c.PodQuery = re("query1")
				c.ExcludePodQuery = []*regexp.Regexp{re("exp1"), re("exp2")}
				c.Timestamps = true
				c.TimestampFormat = stern.TimestampFormatDefault
				c.Location = utc
				c.ContainerQuery = re("container1")
				c.ExcludeContainerQuery = []*regexp.Regexp{re("exc1"), re("exc2")}
				c.ContainerStates = []stern.ContainerState{stern.RUNNING, stern.TERMINATED}
				c.Exclude = []*regexp.Regexp{re("ex1"), re("ex2")}
				c.Include = []*regexp.Regexp{re("in1"), re("in2")}
				c.Highlight = []*regexp.Regexp{re("hi1"), re("hi2")}
				c.InitContainers = false
				c.EphemeralContainers = false
				c.Since = 1 * time.Hour
				c.AllNamespaces = true
				c.LabelSelector = labelSelector
				c.FieldSelector = fieldSelector
				c.TailLines = ptr.To[int64](10)
				c.Follow = false
				c.Resource = "res1"
				c.OnlyLogLines = true
				c.MaxLogRequests = 30

				return c
			}(),
			false,
		},
		{
			"fieldSelector without node",
			func() *options {
				o := NewOptions(streams)
				o.fieldSelector = "f=field"

				return o
			}(),
			func() *stern.Config {
				c := defaultConfig()
				sel, _ := fields.ParseSelector("f=field")
				c.FieldSelector = sel

				return c
			}(),
			false,
		},
		{
			"node without fieldSelector",
			func() *options {
				o := NewOptions(streams)
				o.node = "node1"

				return o
			}(),
			func() *stern.Config {
				c := defaultConfig()
				sel, _ := fields.ParseSelector("spec.nodeName=node1")
				c.FieldSelector = sel

				return c
			}(),
			false,
		},
		{
			"timestamp=short",
			func() *options {
				o := NewOptions(streams)
				o.timestamps = "short"

				return o
			}(),
			func() *stern.Config {
				c := defaultConfig()
				c.Timestamps = true
				c.TimestampFormat = stern.TimestampFormatShort

				return c
			}(),
			false,
		},
		{
			"noFollow has the different default",
			func() *options {
				o := NewOptions(streams)
				o.noFollow = true // Follow = false

				return o
			}(),
			func() *stern.Config {
				c := defaultConfig()
				c.Follow = false
				c.MaxLogRequests = 5 // default of noFollow

				return c
			}(),
			false,
		},
		{
			"nil should be allowed",
			func() *options {
				o := NewOptions(streams)
				o.excludePod = nil
				o.excludeContainer = nil
				o.containerStates = nil
				o.namespaces = nil
				o.exclude = nil
				o.include = nil
				o.highlight = nil

				return o
			}(),
			func() *stern.Config {
				c := defaultConfig()
				c.ContainerStates = []stern.ContainerState{}

				return c
			}(),
			false,
		},
		{
			"error podQuery",
			func() *options {
				o := NewOptions(streams)
				o.podQuery = "[invalid"

				return o
			}(),
			nil,
			true,
		},
		{
			"error excludePod",
			func() *options {
				o := NewOptions(streams)
				o.excludePod = []string{"exp1", "[invalid"}

				return o
			}(),
			nil,
			true,
		},
		{
			"error container",
			func() *options {
				o := NewOptions(streams)
				o.container = "[invalid"

				return o
			}(),
			nil,
			true,
		},
		{
			"error excludeContainer",
			func() *options {
				o := NewOptions(streams)
				o.excludeContainer = []string{"exc1", "[invalid"}

				return o
			}(),
			nil,
			true,
		},
		{
			"error exclude",
			func() *options {
				o := NewOptions(streams)
				o.exclude = []string{"ex1", "[invalid"}

				return o
			}(),
			nil,
			true,
		},
		{
			"error include",
			func() *options {
				o := NewOptions(streams)
				o.include = []string{"in1", "[invalid"}

				return o
			}(),
			nil,
			true,
		},
		{
			"error highlight",
			func() *options {
				o := NewOptions(streams)
				o.highlight = []string{"hi1", "[invalid"}

				return o
			}(),
			nil,
			true,
		},
		{
			"error containerStates",
			func() *options {
				o := NewOptions(streams)
				o.containerStates = []string{"running", "invalid"}

				return o
			}(),
			nil,
			true,
		},
		{
			"error selector",
			func() *options {
				o := NewOptions(streams)
				o.selector = "-"

				return o
			}(),
			nil,
			true,
		},
		{
			"error fieldSelector",
			func() *options {
				o := NewOptions(streams)
				o.fieldSelector = "-"

				return o
			}(),
			nil,
			true,
		},
		{
			"error color",
			func() *options {
				o := NewOptions(streams)
				o.color = "invalid"

				return o
			}(),
			nil,
			true,
		},
		{
			"error output",
			func() *options {
				o := NewOptions(streams)
				o.output = "invalid"

				return o
			}(),
			nil,
			true,
		},
		{
			"error timezone",
			func() *options {
				o := NewOptions(streams)
				o.timezone = "invalid"

				return o
			}(),
			nil,
			true,
		},
		{
			"error timestamps",
			func() *options {
				o := NewOptions(streams)
				o.timestamps = "invalid"

				return o
			}(),
			nil,
			true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.o.sternConfig()
			if tt.wantError {
				if err == nil {
					t.Errorf("expected error, but got no error")
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			// We skip the template as it is difficult to check
			// and is tested in TestOptionsGenerateTemplate().
			got.Template = nil

			if !reflect.DeepEqual(tt.want, got) {
				t.Errorf("want %+v, but got %+v", tt.want, got)
			}
		})
	}
}

func TestOptionsOverrideFlagSetDefaultFromConfig(t *testing.T) {
	t.Setenv("STERNCONFIG", "")
	if err := os.Unsetenv("STERNCONFIG"); err != nil {
		t.Fatal(err)
	}

	orig := defaultConfigFilePath
	defer func() {
		defaultConfigFilePath = orig
	}()

	defaultConfigFilePath = "./config.yaml"
	wd, _ := os.Getwd()

	tests := []struct {
		name                    string
		flagConfigFilePathValue string
		flagTailValue           string
		expectedTailValue       int64
		wantErr                 bool
	}{
		{
			name:                    "--config=testdata/config-tail1.yaml",
			flagConfigFilePathValue: filepath.Join(wd, "testdata/config-tail1.yaml"),
			expectedTailValue:       1,
			wantErr:                 false,
		},
		{
			name:                    "--config=testdata/config-empty.yaml",
			flagConfigFilePathValue: filepath.Join(wd, "testdata/config-empty.yaml"),
			expectedTailValue:       -1,
			wantErr:                 false,
		},
		{
			name:                    "--config=config-not-exist.yaml",
			flagConfigFilePathValue: filepath.Join(wd, "config-not-exist.yaml"),
			wantErr:                 true,
		},
		{
			name:                    "--config=config-invalid.yaml",
			flagConfigFilePathValue: filepath.Join(wd, "testdata/config-invalid.yaml"),
			wantErr:                 true,
		},
		{
			name:                    "--config=config-unknown-option.yaml",
			flagConfigFilePathValue: filepath.Join(wd, "testdata/config-unknown-option.yaml"),
			expectedTailValue:       1,
			wantErr:                 false,
		},
		{
			name:                    "--config=config-tail-invalid-value.yaml",
			flagConfigFilePathValue: filepath.Join(wd, "testdata/config-tail-invalid-value.yaml"),
			wantErr:                 true,
		},
		{
			name:              "config file path is not specified and config file does not exist",
			expectedTailValue: -1,
			wantErr:           false,
		},
		{
			name:                    "--config=testdata/config-tail1.yaml and --tail=2",
			flagConfigFilePathValue: filepath.Join(wd, "testdata/config-tail1.yaml"),
			flagTailValue:           "2",
			expectedTailValue:       2,
			wantErr:                 false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := NewOptions(genericiooptions.NewTestIOStreamsDiscard())
			fs := pflag.NewFlagSet("", pflag.ExitOnError)
			o.AddFlags(fs)

			args := []string{}
			if tt.flagConfigFilePathValue != "" {
				args = append(args, "--config="+tt.flagConfigFilePathValue)
			}
			if tt.flagTailValue != "" {
				args = append(args, "--tail="+tt.flagTailValue)
			}

			if err := fs.Parse(args); err != nil {
				t.Fatal(err)
			}

			err := o.overrideFlagSetDefaultFromConfig(fs)
			if tt.wantErr {
				if err == nil {
					t.Error("expected err, but got nil")
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected err: %v", err)
			}

			if tt.expectedTailValue != o.tail {
				t.Errorf("expected %d for tail, but got %d", tt.expectedTailValue, o.tail)
			}
		})
	}
}

func TestOptionsOverrideFlagSetDefaultFromConfigNullValues(t *testing.T) {
	t.Setenv("STERNCONFIG", "")
	if err := os.Unsetenv("STERNCONFIG"); err != nil {
		t.Fatal(err)
	}

	o := NewOptions(genericiooptions.NewTestIOStreamsDiscard())
	fs := pflag.NewFlagSet("", pflag.ExitOnError)
	o.AddFlags(fs)
	if err := fs.Parse([]string{"--config=testdata/config-null-values.yaml"}); err != nil {
		t.Fatal(err)
	}

	if err := o.overrideFlagSetDefaultFromConfig(fs); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}

	if o.tail != -1 {
		t.Errorf("expected -1 for tail, but got %d", o.tail)
	}
	if o.selector != "" {
		t.Errorf("expected empty selector, but got %q", o.selector)
	}
	if o.template != "" {
		t.Errorf("expected empty template, but got %q", o.template)
	}
	if len(o.exclude) != 0 {
		t.Errorf("expected no exclude, but got %v", o.exclude)
	}
}

func TestOptionsOverrideFlagSetDefaultFromConfigArray(t *testing.T) {
	t.Setenv("STERNCONFIG", "")
	if err := os.Unsetenv("STERNCONFIG"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		config string
		want   []string
	}{
		{
			config: "testdata/config-string.yaml",
			want:   []string{"hello-world"},
		},
		{
			config: "testdata/config-array0.yaml",
			want:   []string{},
		},
		{
			config: "testdata/config-array1.yaml",
			want:   []string{"abcd"},
		},
		{
			config: "testdata/config-array2.yaml",
			want:   []string{"abcd", "efgh"},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.config, func(t *testing.T) {
			o := NewOptions(genericiooptions.NewTestIOStreamsDiscard())
			fs := pflag.NewFlagSet("", pflag.ExitOnError)
			o.AddFlags(fs)
			if err := fs.Parse([]string{"--config=" + tt.config}); err != nil {
				t.Fatal(err)
			}
			if err := o.overrideFlagSetDefaultFromConfig(fs); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(tt.want, o.exclude) {
				t.Errorf("expected %v, but got %v", tt.want, o.exclude)
			}
		})
	}

}

func TestOptionsContextLines(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantBefore int
		wantAfter  int
	}{
		{
			name:       "defaults",
			args:       []string{},
			wantBefore: 0,
			wantAfter:  0,
		},
		{
			name:       "context-lines sets both",
			args:       []string{"--context-lines=3"},
			wantBefore: 3,
			wantAfter:  3,
		},
		{
			name:       "before and after independently",
			args:       []string{"--before-context=2", "--after-context=4"},
			wantBefore: 2,
			wantAfter:  4,
		},
		{
			name:       "before-context overrides context-lines",
			args:       []string{"--context-lines=3", "--before-context=1"},
			wantBefore: 1,
			wantAfter:  3,
		},
		{
			name:       "after-context overrides context-lines",
			args:       []string{"--context-lines=3", "--after-context=5"},
			wantBefore: 3,
			wantAfter:  5,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := NewOptions(genericiooptions.NewTestIOStreamsDiscard())
			fs := pflag.NewFlagSet("", pflag.ExitOnError)
			o.AddFlags(fs)
			if err := fs.Parse(tt.args); err != nil {
				t.Fatal(err)
			}
			o.podQuery = "."
			cfg, err := o.sternConfig()
			if err != nil {
				t.Fatalf("sternConfig() failed: %v", err)
			}
			if cfg.BeforeContext != tt.wantBefore || cfg.AfterContext != tt.wantAfter {
				t.Errorf("got (before=%d, after=%d), want (before=%d, after=%d)",
					cfg.BeforeContext, cfg.AfterContext, tt.wantBefore, tt.wantAfter)
			}
		})
	}
}
