package platform

import (
	"baiz/internal/modelapi"
	"context"
	"errors"
	"testing"
)

func TestModelConnectionProbeBudget(t *testing.T) {
	for _, test := range []struct {
		name           string
		failure        error
		failures, want int
	}{
		{"timeout budget", context.DeadlineExceeded, 9, 5},
		{"read timeout then success", &modelapi.APIError{Code: "request_timeout"}, 2, 3},
		{"auth failure", &modelapi.APIError{HTTPStatus: 401}, 2, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			_, attempts, err := testModelConnection(context.Background(), 0, func(context.Context) (map[string]any, error) {
				calls++
				if calls <= test.failures {
					return nil, test.failure
				}
				return map[string]any{}, nil
			})
			if attempts != test.want || calls != test.want || (err != nil) != (calls <= test.failures) {
				t.Fatalf("calls=%d attempts=%d err=%v", calls, attempts, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, attempts, err := testModelConnection(ctx, 0, nil)
	if attempts != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
}
