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
