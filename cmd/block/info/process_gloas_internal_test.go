// Copyright © 2026 Weald Technology Trading.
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

package blockinfo

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/OffchainLabs/go-bitfield"
	eth2client "github.com/attestantio/go-eth2-client"
	"github.com/attestantio/go-eth2-client/api"
	apiv1 "github.com/attestantio/go-eth2-client/api/v1"
	"github.com/attestantio/go-eth2-client/spec"
	"github.com/attestantio/go-eth2-client/spec/altair"
	"github.com/attestantio/go-eth2-client/spec/deneb"
	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/stretchr/testify/require"
)

// gloasClient is an offline beacon node serving a single Gloas block.
type gloasClient struct {
	eth2client.Service

	block            *spec.VersionedSignedBeaconBlock
	committees       []*apiv1.BeaconCommittee
	blobSidecarCalls int
}

func (c *gloasClient) Spec(_ context.Context, _ *api.SpecOpts) (*api.Response[map[string]any], error) {
	return &api.Response[map[string]any]{
		Data: map[string]any{
			"SECONDS_PER_SLOT": 12 * time.Second,
			"SLOTS_PER_EPOCH":  uint64(32),
		},
	}, nil
}

func (c *gloasClient) Genesis(_ context.Context, _ *api.GenesisOpts) (*api.Response[*apiv1.Genesis], error) {
	return &api.Response[*apiv1.Genesis]{
		Data: &apiv1.Genesis{GenesisTime: time.Unix(1606824023, 0)},
	}, nil
}

func (c *gloasClient) SignedBeaconBlock(_ context.Context, _ *api.SignedBeaconBlockOpts) (*api.Response[*spec.VersionedSignedBeaconBlock], error) {
	return &api.Response[*spec.VersionedSignedBeaconBlock]{Data: c.block}, nil
}

func (c *gloasClient) BeaconCommittees(_ context.Context, _ *api.BeaconCommitteesOpts) (*api.Response[[]*apiv1.BeaconCommittee], error) {
	return &api.Response[[]*apiv1.BeaconCommittee]{Data: c.committees}, nil
}

func (c *gloasClient) BlobSidecars(_ context.Context, _ *api.BlobSidecarsOpts) (*api.Response[[]*deneb.BlobSidecar], error) {
	c.blobSidecarCalls++

	return nil, &api.Error{StatusCode: 400, Data: []byte("blob sidecars are not supported from Gloas onwards")}
}

func testGloasBlock() *spec.VersionedSignedBeaconBlock {
	aggregationBits := bitfield.NewBitlist(4)
	aggregationBits.SetBitAt(0, true)
	aggregationBits.SetBitAt(2, true)
	committeeBits := bitfield.NewBitvector64()
	committeeBits.SetBitAt(0, true)

	return &spec.VersionedSignedBeaconBlock{
		Version: spec.DataVersionGloas,
		Gloas: &gloas.SignedBeaconBlock{
			Message: &gloas.BeaconBlock{
				Slot:          100,
				ProposerIndex: 7,
				Body: &gloas.BeaconBlockBody{
					ETH1Data: &phase0.ETH1Data{},
					SyncAggregate: &altair.SyncAggregate{
						SyncCommitteeBits: bitfield.NewBitvector512(),
					},
					Attestations: []*gloas.Attestation{
						{
							AggregationBits: aggregationBits,
							Data: &phase0.AttestationData{
								Slot: 99,
								// In Gloas the index is a payload availability vote, not a committee index.
								Index:  1,
								Source: &phase0.Checkpoint{},
								Target: &phase0.Checkpoint{},
							},
							CommitteeBits: committeeBits,
						},
					},
					SignedExecutionPayloadBid: &gloas.SignedExecutionPayloadBid{
						Message: &gloas.ExecutionPayloadBid{
							BuilderIndex:       14,
							Value:              83178519,
							BlobKZGCommitments: []deneb.KZGCommitment{{0x01}, {0x02}},
						},
					},
					ParentExecutionRequests: &gloas.ExecutionRequests{},
				},
			},
		},
	}
}

func TestProcessGloasBlock(t *testing.T) {
	client := &gloasClient{
		block: testGloasBlock(),
		committees: []*apiv1.BeaconCommittee{
			{Slot: 99, Index: 0, Validators: []phase0.ValidatorIndex{10, 11, 12, 13}},
		},
	}

	// Capture the block output, which is written to stdout.
	stdout := os.Stdout
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = writer
	_, err = process(context.Background(), &dataIn{
		eth2Client: client,
		blockID:    "100",
		verbose:    true,
	})
	os.Stdout = stdout
	require.NoError(t, writer.Close())
	output, readErr := io.ReadAll(reader)
	require.NoError(t, readErr)
	require.NoError(t, err)

	text := string(output)
	require.Contains(t, text, "Slot: 100\n")
	require.Contains(t, text, "Execution payload bid builder index: 14\n")
	require.Contains(t, text, "Execution payload bid value: 0.083178519 Ether\n")
	require.Contains(t, text, "Blobs: 2\n")
	// The payload vote in the attestation data index must not hide the attesting validators.
	require.Contains(t, text, "Attesting indices: 10 12\n")
	require.Zero(t, client.blobSidecarCalls, "blob sidecars must not be requested for Gloas")
}
