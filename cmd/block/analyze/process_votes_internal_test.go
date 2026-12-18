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

package blockanalyze

import (
	"context"
	"testing"

	"github.com/OffchainLabs/go-bitfield"
	"github.com/attestantio/go-eth2-client/api"
	apiv1 "github.com/attestantio/go-eth2-client/api/v1"
	"github.com/attestantio/go-eth2-client/spec"
	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/stretchr/testify/require"
)

func gloasAttestation(slot phase0.Slot, dataIndex phase0.CommitteeIndex, aggregationBits uint64, committees ...uint64) *spec.VersionedAttestation {
	committeeBits := bitfield.NewBitvector64()
	for _, committee := range committees {
		committeeBits.SetBitAt(committee, true)
	}

	return &spec.VersionedAttestation{
		Version: spec.DataVersionGloas,
		Gloas: &gloas.Attestation{
			AggregationBits: bitfield.NewBitlist(aggregationBits),
			Data: &phase0.AttestationData{
				Slot:  slot,
				Index: dataIndex,
			},
			CommitteeBits: committeeBits,
		},
	}
}

func TestVotePositions(t *testing.T) {
	c := &command{
		committeeSizes: map[phase0.Slot]map[phase0.CommitteeIndex]uint64{
			10: {0: 2, 1: 3},
		},
	}

	tests := []struct {
		name        string
		attestation *spec.VersionedAttestation
		positions   []votePosition
		err         string
	}{
		{
			name:        "GloasMultipleCommittees",
			attestation: gloasAttestation(10, 1, 5, 0, 1),
			positions: []votePosition{
				{committee: 0, offset: 0, committeeSize: 2},
				{committee: 0, offset: 1, committeeSize: 2},
				{committee: 1, offset: 0, committeeSize: 3},
				{committee: 1, offset: 1, committeeSize: 3},
				{committee: 1, offset: 2, committeeSize: 3},
			},
		},
		{
			name:        "GloasPayloadVoteIgnoredForCommittee",
			attestation: gloasAttestation(10, 1, 2, 0),
			positions: []votePosition{
				{committee: 0, offset: 0, committeeSize: 2},
				{committee: 0, offset: 1, committeeSize: 2},
			},
		},
		{
			name:        "GloasUnknownCommittee",
			attestation: gloasAttestation(10, 0, 2, 2),
			err:         "no information for committee 2 at slot 10",
		},
		{
			name:        "GloasSizeMismatch",
			attestation: gloasAttestation(10, 0, 4, 0, 1),
			err:         "committee bits cover 5 validators but aggregation bits cover 4",
		},
		{
			name: "Phase0",
			attestation: &spec.VersionedAttestation{
				Version: spec.DataVersionPhase0,
				Phase0: &phase0.Attestation{
					AggregationBits: bitfield.NewBitlist(2),
					Data:            &phase0.AttestationData{Slot: 10, Index: 7},
				},
			},
			positions: []votePosition{
				{committee: 7, offset: 0, committeeSize: 2},
				{committee: 7, offset: 1, committeeSize: 2},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			positions, err := c.votePositions(context.Background(), test.attestation)
			if test.err != "" {
				require.EqualError(t, err, test.err)

				return
			}
			require.NoError(t, err)
			require.Equal(t, test.positions, positions)
		})
	}
}

// TestVotesAcrossCommittees ensures that votes from different committees that share
// aggregation bit offsets are not treated as duplicates.
func TestVotesAcrossCommittees(t *testing.T) {
	c := &command{
		committeeSizes: map[phase0.Slot]map[phase0.CommitteeIndex]uint64{
			10: {0: 2, 1: 2},
		},
	}
	votes := make(map[phase0.Slot]map[phase0.CommitteeIndex]bitfield.Bitlist)

	// Vote from the first validator of committee 0.
	first, err := c.votePositions(context.Background(), gloasAttestation(10, 1, 2, 0))
	require.NoError(t, err)
	setVote(votes, 10, first[0])

	// The first validator of committee 1 shares aggregation bit 0, but is a different vote.
	second, err := c.votePositions(context.Background(), gloasAttestation(10, 1, 2, 1))
	require.NoError(t, err)
	require.False(t, hasVote(votes, 10, second[0]))

	// The same validator in a differently-packed attestation is a duplicate.
	third, err := c.votePositions(context.Background(), gloasAttestation(10, 0, 4, 0, 1))
	require.NoError(t, err)
	require.True(t, hasVote(votes, 10, third[0]))
	require.False(t, hasVote(votes, 10, third[2]))
}

type countingValidatorsProvider struct {
	validators map[phase0.ValidatorIndex]*apiv1.Validator
	calls      int
}

func (p *countingValidatorsProvider) Validators(_ context.Context, _ *api.ValidatorsOpts) (*api.Response[map[phase0.ValidatorIndex]*apiv1.Validator], error) {
	p.calls++

	return &api.Response[map[phase0.ValidatorIndex]*apiv1.Validator]{Data: p.validators}, nil
}

func TestCalcCommitteeSizes(t *testing.T) {
	tests := []struct {
		name        string
		active      uint64
		slotInEpoch uint64
		sizes       map[phase0.CommitteeIndex]uint64
	}{
		{
			name:        "SingleCommittee",
			active:      256,
			slotInEpoch: 3,
			sizes:       map[phase0.CommitteeIndex]uint64{0: 8},
		},
		{
			name:        "UnevenSplitFirstSlot",
			active:      100,
			slotInEpoch: 0,
			sizes:       map[phase0.CommitteeIndex]uint64{0: 3},
		},
		{
			name:        "UnevenSplitRoundsUp",
			active:      100,
			slotInEpoch: 7,
			sizes:       map[phase0.CommitteeIndex]uint64{0: 4},
		},
		{
			name:        "MultipleCommittees",
			active:      8192,
			slotInEpoch: 31,
			sizes:       map[phase0.CommitteeIndex]uint64{0: 128, 1: 128},
		},
		{
			name:        "CappedCommittees",
			active:      32 * 128 * 100,
			slotInEpoch: 0,
			sizes:       committeesOfSize(64, 200),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.sizes, calcCommitteeSizes(test.active, 32, 128, 64, test.slotInEpoch))
		})
	}

	// Every active validator must be in exactly one committee in the epoch.
	for _, active := range []uint64{1, 31, 32, 2000, 10001, 32*128*2 + 5, 1048577} {
		total := uint64(0)
		for slot := range uint64(32) {
			for _, size := range calcCommitteeSizes(active, 32, 128, 64, slot) {
				total += size
			}
		}
		require.Equal(t, active, total, "active %d", active)
	}
}

func committeesOfSize(count uint64, size uint64) map[phase0.CommitteeIndex]uint64 {
	sizes := make(map[phase0.CommitteeIndex]uint64, count)
	for i := range count {
		sizes[phase0.CommitteeIndex(i)] = size
	}

	return sizes
}

func TestActiveValidatorsAtEpoch(t *testing.T) {
	validator := func(activation phase0.Epoch, exit phase0.Epoch) *apiv1.Validator {
		return &apiv1.Validator{Validator: &phase0.Validator{ActivationEpoch: activation, ExitEpoch: exit}}
	}
	farFuture := phase0.Epoch(0xffffffffffffffff)
	provider := &countingValidatorsProvider{
		validators: map[phase0.ValidatorIndex]*apiv1.Validator{
			0: validator(0, farFuture),  // Always active.
			1: validator(5, farFuture),  // Activated at epoch 5.
			2: validator(0, 8),          // Exited at epoch 8.
			3: validator(20, farFuture), // Not yet active.
		},
	}
	c := &command{
		validatorsProvider: provider,
		activeValidators:   make(map[phase0.Epoch]uint64),
	}

	for epoch, expected := range map[phase0.Epoch]uint64{4: 2, 5: 3, 7: 3, 8: 2, 20: 3} {
		active, err := c.activeValidatorsAtEpoch(context.Background(), epoch)
		require.NoError(t, err)
		require.Equal(t, expected, active, "epoch %d", epoch)
	}
	require.Equal(t, 1, provider.calls, "validators should be requested once")
}

// TestProcessParentBlockSkipsOldVotes ensures votes older than the analysis window are not resolved.
func TestProcessParentBlockSkipsOldVotes(t *testing.T) {
	attestation := gloasAttestation(5, 0, 2, 0)
	attestation.Gloas.AggregationBits.SetBitAt(0, true)
	attestation.Gloas.Data.Source = &phase0.Checkpoint{}
	attestation.Gloas.Data.Target = &phase0.Checkpoint{}
	block := &spec.VersionedSignedBeaconBlock{
		Version: spec.DataVersionGloas,
		Gloas: &gloas.SignedBeaconBlock{
			Message: &gloas.BeaconBlock{
				Slot: 8,
				Body: &gloas.BeaconBlockBody{Attestations: []*gloas.Attestation{attestation.Gloas}},
			},
		},
	}

	// There is no chain time, so any attempt to resolve committees for the vote would panic.
	c := &command{
		priorAttestations: make(map[string]*attestationDataInfo),
		votes:             make(map[phase0.Slot]map[phase0.CommitteeIndex]bitfield.Bitlist),
		committeeSizes:    make(map[phase0.Slot]map[phase0.CommitteeIndex]uint64),
	}

	require.NoError(t, c.processParentBlock(context.Background(), block, 6))
	require.Empty(t, c.votes)

	// The same vote inside the window is recorded.
	c.committeeSizes[5] = map[phase0.CommitteeIndex]uint64{0: 2}
	require.NoError(t, c.processParentBlock(context.Background(), block, 5))
	require.Contains(t, c.votes, phase0.Slot(5))
}
