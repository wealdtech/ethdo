// Copyright © 2026 Weald Technology Trading
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package util

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestConnectToBeaconNodeRoutes(t *testing.T) {
	for _, test := range []struct {
		name        string
		explicit    string
		localActive bool
		fallback    string
		custom      bool
		logFallback bool
		attempts    []string
		wantWarning bool
		wantError   string
	}{
		{name: "explicit", explicit: "explicit", custom: true, attempts: []string{"explicit"}},
		{name: "explicit failure", explicit: "down", custom: true, attempts: []string{"down"}, wantError: "failed to connect to beacon node"},
		{name: "second local", localActive: true, custom: true, attempts: []string{"down", "local"}},
		{name: "fallback", logFallback: true, attempts: []string{"down", "fallback"}, wantWarning: true},
		{name: "quiet fallback", attempts: []string{"down", "fallback"}},
		{name: "fallback failure", fallback: "down", attempts: []string{"down", "down"}, wantError: "failed to connect to any beacon node"},
		{name: "no custom fallback", custom: true, logFallback: true, attempts: []string{"down"}, wantError: "--connection"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var attempts []string
			var mu sync.Mutex
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				node, endpoint, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
				w.Header().Set("Content-Type", "application/json")
				switch endpoint {
				case "eth/v1/node/syncing":
					mu.Lock()
					attempts = append(attempts, node)
					mu.Unlock()
					if node == "down" {
						http.Error(w, "unavailable", http.StatusServiceUnavailable)
						return
					}
					_, _ = io.WriteString(w, `{"data":{"head_slot":"1","sync_distance":"0","is_syncing":false}}`)
				case "eth/v1/node/version":
					_, _ = io.WriteString(w, `{"data":{"version":"test"}}`)
				default:
					t.Errorf("unexpected request to %s", req.URL.Path)
					http.NotFound(w, req)
				}
			}))
			t.Cleanup(server.Close)

			locals, fallback := defaultBeaconNodeAddresses, fallbackBeaconNode
			t.Cleanup(func() { defaultBeaconNodeAddresses, fallbackBeaconNode = locals, fallback })
			defaultBeaconNodeAddresses = []string{server.URL + "/down"}
			if test.localActive {
				defaultBeaconNodeAddresses = append(defaultBeaconNodeAddresses, server.URL+"/local")
			}
			fallbackBeaconNode = server.URL + "/fallback"
			if test.fallback != "" {
				fallbackBeaconNode = server.URL + "/" + test.fallback
			}

			stderr, err := os.CreateTemp(t.TempDir(), "stderr")
			require.NoError(t, err)
			previousStderr := os.Stderr
			t.Cleanup(func() {
				os.Stderr = previousStderr
				require.NoError(t, stderr.Close())
			})
			os.Stderr = stderr

			opts := &ConnectOpts{Timeout: time.Second, CustomSpecSupport: test.custom, LogFallback: test.logFallback}
			if test.explicit != "" {
				opts.Address = server.URL + "/" + test.explicit
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client, err := ConnectToBeaconNode(ctx, opts)
			mu.Lock()
			got := append([]string(nil), attempts...)
			mu.Unlock()
			require.Equal(t, test.attempts, got)
			if test.wantError != "" {
				require.ErrorContains(t, err, test.wantError)
				require.Nil(t, client)
			} else {
				require.NoError(t, err)
				require.NotNil(t, client)
			}
			warning, err := os.ReadFile(stderr.Name())
			require.NoError(t, err)
			if test.wantWarning {
				require.Contains(t, string(warning), "attempting to use mainnet fallback")
			} else {
				require.Empty(t, warning)
			}
		})
	}
}

func TestConnectToBeaconNodeValidatesOptions(t *testing.T) {
	_, err := ConnectToBeaconNode(context.Background(), nil)
	require.EqualError(t, err, "no options specified")
	_, err = ConnectToBeaconNode(context.Background(), &ConnectOpts{})
	require.EqualError(t, err, "no timeout specified")
}
