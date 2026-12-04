package downloads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceCandidatesAndInstallerEnvironment(t *testing.T) {
	for _, origin := range []string{AndroidOfficial + "commandlinetools-win.zip", AndroidOfficial + "sys-img/google_apis/image.zip", "https://files.pythonhosted.org/packages/ab/tool.whl"} {
		mirror := (Policy{Mirror}).Candidates(origin)
		if len(mirror) != 2 || mirror[1] != origin || !strings.Contains(mirror[0], ".edu.cn/") && !strings.Contains(mirror[0], "huaweicloud.com/") {
			t.Fatal(mirror)
		}
		if got := (Policy{Official}).Candidates(origin); !reflect.DeepEqual(got, []string{origin}) {
			t.Fatal(got)
		}
	}
	for _, origin := range []string{"http://files.pythonhosted.org/packages/a", "https://pypi.org/pypi/uv/json", "https://api.example.test/target", "https://files.pythonhosted.org.evil.test/packages/a"} {
		if got := (Policy{Mirror}).Candidates(origin); !reflect.DeepEqual(got, []string{origin}) {
			t.Fatal(got)
		}
	}
	base := []string{"KEEP=value", "UV_EXTRA_INDEX_URL=https://unexpected.test", "UV_FIND_LINKS=https://unexpected.test", "UV_ASTRAL_MIRROR_URL=https://unexpected.test", "PIP_INDEX_URL=https://unexpected.test"}
	for _, mode := range []Mode{Mirror, Official} {
		env := (Policy{mode}).PythonEnv(base, "https://accelerator.test/")
		text := strings.Join(env, "\n")
		if strings.Contains(text, "unexpected.test") || !strings.Contains(text, "KEEP=value") || !strings.Contains(text, "UV_NO_CONFIG=true") {
			t.Fatal(env)
		}
		if mode == Official && (strings.Contains(text, "accelerator.test") || strings.Contains(text, "tuna")) {
			t.Fatal(env)
		}
		if mode == Mirror && (!strings.Contains(text, PyPIMirror) || !strings.Contains(text, "https://accelerator.test/"+PythonOfficial)) {
			t.Fatal(env)
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestArtifactMirrorFallbackOfficialOnlyAndCancellation(t *testing.T) {
	for _, source := range []string{AndroidOfficial + "tools.zip", "https://files.pythonhosted.org/packages/ab/uv.whl"} {
		for _, scenario := range []string{"mirror-success", "mirror-corrupt", "mirror-404", "official", "cancelled"} {
			t.Run(source+"/"+scenario, func(t *testing.T) {
				mode := Mirror
				if scenario == "official" {
					mode = Official
				}
				ctx, cancel := context.WithCancel(WithPolicy(context.Background(), Policy{mode}))
				defer cancel()
				payload := []byte("verified vendor artifact")
				sum := sha256.Sum256(payload)
				var calls, stages []string
				client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
					calls = append(calls, r.URL.String())
					data, status := payload, 200
					if r.URL.String() != source {
						switch scenario {
						case "mirror-corrupt":
							data = []byte("bad")
						case "mirror-404":
							status = 404
						case "cancelled":
							cancel()
							return nil, ctx.Err()
						}
					}
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(data))), Header: make(http.Header), Request: r}, nil
				})}
				dest := filepath.Join(t.TempDir(), "archive")
				err := Artifact(ctx, client, source, dest, int64(len(payload)), sha256.New(), hex.EncodeToString(sum[:]), func(stage string, _, _ int64) { stages = append(stages, stage) })
				if scenario == "cancelled" {
					if err == nil || len(calls) != 1 {
						t.Fatal(err, calls)
					}
					if _, e := os.Stat(dest); !os.IsNotExist(e) {
						t.Fatal(e)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				body, e := os.ReadFile(dest)
				if e != nil || string(body) != string(payload) {
					t.Fatal(string(body), e)
				}
				switch scenario {
				case "official":
					if !reflect.DeepEqual(calls, []string{source}) {
						t.Fatal(calls)
					}
				case "mirror-success":
					if len(calls) != 1 || calls[0] == source {
						t.Fatal(calls)
					}
				default:
					if len(calls) != 2 || calls[1] != source || !strings.Contains(strings.Join(stages, " "), "回退官方") {
						t.Fatal(calls, stages)
					}
				}
			})
		}
	}
}

func TestArtifactRejectsUnknownOriginWithoutRequest(t *testing.T) {
	called := false
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) { called = true; return nil, nil })}
	err := Artifact(context.Background(), client, "https://unexpected.test/tool", filepath.Join(t.TempDir(), "out"), 1, sha256.New(), strings.Repeat("0", 64), nil)
	if err == nil || called {
		t.Fatal(err, called)
	}
}
