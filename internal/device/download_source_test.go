package device

import (
	"baiz/internal/downloads"
	"context"
	"io"
	"strings"
	"testing"
)

type sourceSDKRunner func(context.Context, string, []string, []string, string, io.Writer) error

func (f sourceSDKRunner) RunSDK(ctx context.Context, binary string, args, env []string, input string, out io.Writer) error {
	return f(ctx, binary, args, env, input, out)
}

func TestSDKDownloadSourceFallbackAndOfficialIsolation(t *testing.T) {
	for _, scenario := range []string{"official", "mirror", "missing", "empty-list", "cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			m, _, _ := sdkSetup(t)
			t.Setenv("SDK_TEST_BASE_URL", "https://inherited.test/")
			mode := downloads.Mirror
			if scenario == "official" {
				mode = downloads.Official
			}
			loads := 0
			m.options.DownloadPolicy = func() (downloads.Policy, error) { loads++; return downloads.Policy{Mode: mode}, nil }
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var bases, stages []string
			m.options.SDKRunner = sourceSDKRunner(func(_ context.Context, _ string, _ []string, env []string, _ string, out io.Writer) error {
				var base string
				for _, value := range env {
					if strings.HasPrefix(value, "SDK_TEST_BASE_URL=") {
						if base != "" {
							t.Fatal("duplicate source env", env)
						}
						base = strings.TrimPrefix(value, "SDK_TEST_BASE_URL=")
					}
				}
				bases = append(bases, base)
				if base == "https://inherited.test/" {
					t.Fatal("leaked inherited source")
				}
				if base == downloads.AndroidMirror {
					switch scenario {
					case "missing":
						_, _ = io.WriteString(out, "Warning: Failed to find package 'emulator'")
						return nil
					case "empty-list":
						return nil
					case "cancelled":
						cancel()
						return ctx.Err()
					}
				}
				_, _ = io.WriteString(out, "system-images;android-35;google_apis;"+m.SDKStatus().ABI+" | 1 | Android image | ")
				return nil
			})
			args := []string{"--channel=0", "emulator"}
			if scenario == "empty-list" {
				args = []string{"--list"}
			}
			_, err := m.sdkCommand(ctx, "sdkmanager", args, "y\n", func(p SDKProgress) { stages = append(stages, p.Stage) }, "install fixture")
			if loads != 1 {
				t.Fatal("policy was not snapshotted", loads)
			}
			if scenario == "cancelled" {
				if err == nil || len(bases) != 1 {
					t.Fatal(err, bases)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "missing" || scenario == "empty-list" {
				if len(bases) != 2 || bases[0] != downloads.AndroidMirror || bases[1] != downloads.AndroidOfficial || !strings.Contains(strings.Join(stages, " "), "回退官方") {
					t.Fatal(bases, stages)
				}
			} else if len(bases) != 1 || scenario == "official" && bases[0] != downloads.AndroidOfficial || scenario == "mirror" && bases[0] != downloads.AndroidMirror {
				t.Fatal(bases)
			}
		})
	}
}
