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

package validatorexit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	apiv1 "github.com/attestantio/go-eth2-client/api/v1"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/stretchr/testify/require"
	"github.com/wealdtech/ethdo/beacon"
	e2types "github.com/wealdtech/go-eth2-types/v2"
)

func TestExitBeaconNodeModes(t *testing.T) {
	cwd, err := os.Getwd()
	require.NoError(t, err)

	require.NoError(t, e2types.InitBLS())
	key, err := e2types.GenerateBLSPrivateKey()
	require.NoError(t, err)
	pubkey := phase0.BLSPubKey(key.PublicKey().Marshal())
	state, err := json.Marshal(map[string]*phase0.BeaconState{
		"data": {
			Fork:              &phase0.Fork{},
			LatestBlockHeader: &phase0.BeaconBlockHeader{},
			BlockRoots:        []phase0.Root{{}},
			ETH1Data:          &phase0.ETH1Data{BlockHash: make([]byte, 32)},
			Validators: []*phase0.Validator{{
				PublicKey:             pubkey,
				WithdrawalCredentials: make([]byte, 32),
				ExitEpoch:             ^phase0.Epoch(0),
				WithdrawableEpoch:     ^phase0.Epoch(0),
			}},
			Balances:                    []phase0.Gwei{32_000_000_000},
			JustificationBits:           []byte{0},
			PreviousJustifiedCheckpoint: &phase0.Checkpoint{},
			CurrentJustifiedCheckpoint:  &phase0.Checkpoint{},
			FinalizedCheckpoint:         &phase0.Checkpoint{},
		},
	})
	require.NoError(t, err)

	const submit = "POST /eth/v1/beacon/pool/voluntary_exits"
	responses := map[string]string{
		"GET /eth/v1/node/syncing":             `{"data":{"head_slot":"1","sync_distance":"0","is_syncing":false}}`,
		"GET /eth/v1/node/version":             `{"data":{"version":"test"}}`,
		"GET /eth/v1/beacon/genesis":           fmt.Sprintf(`{"data":{"genesis_time":"1","genesis_validators_root":"%#x","genesis_fork_version":"0x00000000"}}`, phase0.Root{}),
		"GET /eth/v1/config/spec":              `{"data":{"SECONDS_PER_SLOT":"12","SLOTS_PER_EPOCH":"32","FAR_FUTURE_EPOCH":"18446744073709551615","GENESIS_FORK_VERSION":"0x00000000","CAPELLA_FORK_VERSION":"0x03000000","DOMAIN_VOLUNTARY_EXIT":"0x04000000"}}`,
		"GET /eth/v1/config/fork_schedule":     `{"data":[{"previous_version":"0x00000000","current_version":"0x00000000","epoch":"0"}]}`,
		"GET /eth/v2/debug/beacon/states/head": string(state),
		submit:                                 `{}`,
	}
	var requests []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := r.Method + " " + r.URL.Path
		mu.Lock()
		requests = append(requests, request)
		mu.Unlock()
		body, ok := responses[request]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Eth-Consensus-Version", "phase0")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	connectedRequests := []string{
		"GET /eth/v1/node/syncing", "GET /eth/v1/node/version", "GET /eth/v1/beacon/genesis",
		"GET /eth/v1/config/spec", "GET /eth/v1/config/fork_schedule", "GET /eth/v2/debug/beacon/states/head",
	}
	for _, test := range []struct {
		name     string
		prepare  bool
		offline  bool
		cached   bool
		json     bool
		requests []string
	}{
		{name: "prepare offline", prepare: true, requests: connectedRequests},
		{name: "sign offline", offline: true},
		{name: "output JSON", json: true, requests: connectedRequests},
		{name: "submit online", requests: slices.Concat(connectedRequests, []string{submit})},
		{name: "submit online with preparation file", cached: true, requests: slices.Concat(connectedRequests[:4], []string{submit})},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, os.Chdir(t.TempDir()))
			t.Cleanup(func() { require.NoError(t, os.Chdir(cwd)) })
			if test.offline || test.cached {
				data, err := json.Marshal(&beacon.ChainInfo{
					Version: 3,
					Validators: []*beacon.ValidatorInfo{{
						Pubkey:                pubkey,
						WithdrawalCredentials: make([]byte, 32),
						State:                 apiv1.ValidatorStateActiveOngoing,
					}},
					VoluntaryExitDomainType: phase0.DomainType{4},
				})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(offlinePreparationFilename, data, 0o600))
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &command{
				timeout:           time.Second,
				connection:        server.URL,
				customSpecSupport: true,
				prepareOffline:    test.prepare,
				offline:           test.offline,
				json:              test.json,
				privateKey:        fmt.Sprintf("%#x", key.Marshal()),
			}
			require.NoError(t, c.process(ctx))
			output, err := c.output(ctx)
			require.NoError(t, err)
			mu.Lock()
			got := requests
			requests = nil
			mu.Unlock()
			require.ElementsMatch(t, test.requests, got)
			switch {
			case test.prepare:
				require.FileExists(t, offlinePreparationFilename)
			case test.offline:
				require.FileExists(t, exitOperationsFilename)
			case test.json:
				var operation phase0.SignedVoluntaryExit
				require.NoError(t, json.Unmarshal([]byte(output), &operation))
				require.Equal(t, phase0.ValidatorIndex(0), operation.Message.ValidatorIndex)
			}
		})
	}
}
