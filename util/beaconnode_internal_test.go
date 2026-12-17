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
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	eth2client "github.com/attestantio/go-eth2-client"
	"github.com/attestantio/go-eth2-client/api"
	"github.com/stretchr/testify/require"
)

func TestConnectToBeaconNodeRoutes(t *testing.T) {
	for _, test := range []struct {
		name            string
		explicit        string
		secondLocal     string
		fallback        string
		custom          bool
		allowInsecure   bool
		logFallback     bool
		attempts        []string
		wantWarning     bool
		wantHTTPWarning bool
		wantError       string
		wantProbeErrors bool
	}{
		{name: "explicit", explicit: "explicit", custom: true, attempts: []string{"explicit"}, wantHTTPWarning: true},
		{name: "explicit allow insecure", explicit: "explicit", allowInsecure: true, attempts: []string{"explicit"}},
		{name: "explicit failure", explicit: "down", custom: true, attempts: []string{"down"}, wantError: "failed to connect to beacon node", wantHTTPWarning: true},
		{name: "second local", secondLocal: "local", custom: true, attempts: []string{"down", "local"}},
		{name: "fallback", logFallback: true, attempts: []string{"down", "fallback"}, wantWarning: true},
		{name: "quiet fallback", attempts: []string{"down", "fallback"}},
		{name: "fallback failure", fallback: "down", attempts: []string{"down", "down"}, wantError: "failed to connect to any beacon node"},
		{name: "no custom fallback", secondLocal: "down-2", custom: true, logFallback: true, attempts: []string{"down", "down-2"}, wantError: "public mainnet fallback is disabled", wantProbeErrors: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var attempts, specRequests []string
			var mu sync.Mutex
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				node, endpoint, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
				w.Header().Set("Content-Type", "application/json")
				switch endpoint {
				case "eth/v1/node/syncing":
					mu.Lock()
					attempts = append(attempts, node)
					mu.Unlock()
					if strings.HasPrefix(node, "down") {
						http.Error(w, "unavailable", http.StatusServiceUnavailable)
						return
					}
					_, _ = io.WriteString(w, `{"data":{"head_slot":"1","sync_distance":"0","is_syncing":false}}`)
				case "eth/v1/node/version":
					_, _ = io.WriteString(w, `{"data":{"version":"test"}}`)
				case "eth/v2/debug/beacon/states/head":
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Header().Set("Eth-Consensus-Version", "phase0")
					_, _ = w.Write([]byte{0})
				case "eth/v1/config/spec":
					mu.Lock()
					specRequests = append(specRequests, node)
					mu.Unlock()
					_, _ = io.WriteString(w, `{"data":{}}`)
				default:
					t.Errorf("unexpected request to %s", req.URL.Path)
					http.NotFound(w, req)
				}
			}))
			t.Cleanup(server.Close)

			locals, fallback := defaultBeaconNodeAddresses, fallbackBeaconNode
			t.Cleanup(func() { defaultBeaconNodeAddresses, fallbackBeaconNode = locals, fallback })
			defaultBeaconNodeAddresses = []string{server.URL + "/down"}
			if test.secondLocal != "" {
				defaultBeaconNodeAddresses = append(defaultBeaconNodeAddresses, server.URL+"/"+test.secondLocal)
			}
			// The mapped address still reaches the test listener but exercises the remote HTTP warning.
			host, port, err := net.SplitHostPort(server.Listener.Addr().String())
			require.NoError(t, err)
			mappedURL := "http://" + net.JoinHostPort("::ffff:"+host, port)
			fallbackBeaconNode = mappedURL + "/fallback"
			if test.fallback != "" {
				fallbackBeaconNode = mappedURL + "/" + test.fallback
			}

			stderr := captureBeaconNodeOutput(t, &os.Stderr)
			stdout := captureBeaconNodeOutput(t, &os.Stdout)

			opts := &ConnectOpts{Timeout: time.Second, CustomSpecSupport: test.custom, AllowInsecure: test.allowInsecure, LogFallback: test.logFallback}
			if test.explicit != "" {
				opts.Address = mappedURL + "/" + test.explicit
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
				if test.wantProbeErrors {
					require.ErrorIs(t, err, eth2client.ErrNotActive)
					require.ErrorContains(t, err, "--connection")
					require.NotContains(t, err.Error(), "--custom-spec-support")
					remaining := err.Error()
					for _, node := range test.attempts {
						diagnostic := server.URL + "/" + node + ": failed to connect to beacon node: " + eth2client.ErrNotActive.Error()
						_, rest, found := strings.Cut(remaining, diagnostic)
						require.True(t, found, "missing or out-of-order diagnostic for %s in %q", node, remaining)
						remaining = rest
					}
				}
			} else {
				require.NoError(t, err)
				// Both decoders reject the short SSZ response. Only dynamic decoding fetches the spec.
				_, err := client.(eth2client.BeaconStateProvider).BeaconState(ctx, &api.BeaconStateOpts{State: "head"})
				require.ErrorContains(t, err, "failed to decode phase0 beacon state")
				mu.Lock()
				gotSpecs := append([]string(nil), specRequests...)
				mu.Unlock()
				if test.custom {
					require.Equal(t, test.attempts[len(test.attempts)-1:], gotSpecs)
				} else {
					require.Empty(t, gotSpecs)
				}
			}
			warning, err := os.ReadFile(stderr.Name())
			require.NoError(t, err)
			if test.wantWarning {
				require.Contains(t, string(warning), "attempting to use mainnet fallback")
			} else {
				require.Empty(t, warning)
			}
			warning, err = os.ReadFile(stdout.Name())
			require.NoError(t, err)
			if test.wantHTTPWarning {
				require.Contains(t, string(warning), "Connections to remote beacon nodes should be secure")
			} else {
				require.Empty(t, warning)
			}
		})
	}
}

func captureBeaconNodeOutput(t *testing.T, stream **os.File) *os.File {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "beacon-node-output")
	require.NoError(t, err)
	previous := *stream
	*stream = file
	t.Cleanup(func() {
		*stream = previous
		require.NoError(t, file.Close())
	})
	return file
}

func TestConnectToBeaconNodeValidatesOptions(t *testing.T) {
	_, err := ConnectToBeaconNode(context.Background(), nil)
	require.EqualError(t, err, "no options specified")
	_, err = ConnectToBeaconNode(context.Background(), &ConnectOpts{})
	require.EqualError(t, err, "no timeout specified")
}
