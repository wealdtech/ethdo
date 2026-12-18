// Copyright © 2022, 2023 Weald Technology Trading.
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
	"bytes"
	"context"
	"fmt"
	"net/http"

	"github.com/OffchainLabs/go-bitfield"
	eth2client "github.com/attestantio/go-eth2-client"
	"github.com/attestantio/go-eth2-client/api"
	"github.com/attestantio/go-eth2-client/spec"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/pkg/errors"
	standardchaintime "github.com/wealdtech/ethdo/services/chaintime/standard"
	"github.com/wealdtech/ethdo/util"
)

func (c *command) process(ctx context.Context) error {
	// Obtain information we need to process.
	if err := c.setup(ctx); err != nil {
		return err
	}

	blockResponse, err := c.blocksProvider.SignedBeaconBlock(ctx, &api.SignedBeaconBlockOpts{
		Block: c.blockID,
	})
	if err != nil {
		var apiError *api.Error
		if errors.As(err, &apiError) && apiError.StatusCode == http.StatusNotFound {
			return errors.New("empty beacon block")
		}
		return errors.Wrap(err, "failed to obtain beacon block")
	}
	block := blockResponse.Data

	if c.quiet {
		// Quiet mode only reports if the block is present.
		return nil
	}

	slot, err := block.Slot()
	if err != nil {
		return err
	}
	attestations, err := block.Attestations()
	if err != nil {
		return err
	}

	c.analysis = &blockAnalysis{
		Slot: slot,
	}

	// Calculate how many parents we need to fetch.
	minSlot := slot
	for _, attestation := range attestations {
		attestationData, err := attestation.Data()
		if err != nil {
			return errors.Wrap(err, "failed to obtain attestation data")
		}
		if attestationData.Slot < minSlot {
			minSlot = attestationData.Slot
		}
	}
	if c.debug {
		fmt.Printf("Need to fetch blocks to slot %d\n", minSlot)
	}

	if err := c.fetchParents(ctx, block, minSlot); err != nil {
		return err
	}

	return c.analyze(ctx, block)
}

func (c *command) analyze(ctx context.Context, block *spec.VersionedSignedBeaconBlock) error {
	if err := c.analyzeAttestations(ctx, block); err != nil {
		return err
	}

	return c.analyzeSyncCommittees(ctx, block)
}

func (c *command) analyzeAttestations(ctx context.Context, block *spec.VersionedSignedBeaconBlock) error {
	attestations, err := block.Attestations()
	if err != nil {
		return err
	}
	slot, err := block.Slot()
	if err != nil {
		return err
	}

	c.analysis.Attestations = make([]*attestationAnalysis, len(attestations))

	blockVotes := make(map[phase0.Slot]map[phase0.CommitteeIndex]bitfield.Bitlist)
	for i, attestation := range attestations {
		if c.debug {
			fmt.Printf("Processing attestation %d\n", i)
		}

		attestationData, err := attestation.Data()
		if err != nil {
			return errors.Wrap(err, "failed to obtain attestation data")
		}

		analysis := &attestationAnalysis{
			Head:     attestationData.BeaconBlockRoot,
			Target:   attestationData.Target.Root,
			Distance: int(slot - attestationData.Slot),
		}

		root, err := attestation.HashTreeRoot()
		if err != nil {
			return err
		}
		if info, exists := c.priorAttestations[fmt.Sprintf("%#x", root)]; exists {
			analysis.Duplicate = info
		} else {
			aggregationBits, err := attestation.AggregationBits()
			if err != nil {
				return err
			}
			positions, err := c.votePositions(ctx, attestation)
			if err != nil {
				return err
			}

			// Count new votes.
			analysis.PossibleVotes = len(positions)
			for j, position := range positions {
				if aggregationBits.BitAt(uint64(j)) {
					analysis.Votes++
					if hasVote(blockVotes, attestationData.Slot, position) {
						// Already attested to in this block; skip.
						continue
					}
					if hasVote(c.votes, attestationData.Slot, position) {
						// Already attested to in a previous block; skip.
						continue
					}
					analysis.NewVotes++
					setVote(blockVotes, attestationData.Slot, position)
				}
			}
			// Calculate head correct.
			analysis.HeadCorrect, err = c.calcHeadCorrect(ctx, attestation)
			if err != nil {
				return err
			}

			// Calculate head timely.
			analysis.HeadTimely = analysis.HeadCorrect && attestationData.Slot == slot-1

			// Calculate source timely.
			analysis.SourceTimely = attestationData.Slot >= slot-5

			// Calculate target correct.
			analysis.TargetCorrect, err = c.calcTargetCorrect(ctx, attestation)
			if err != nil {
				return err
			}

			// Calculate target timely.
			if block.Version < spec.DataVersionDeneb {
				analysis.TargetTimely = attestationData.Slot >= slot-32
			} else {
				analysis.TargetTimely = true
			}
		}

		// Calculate score and value.
		if analysis.TargetCorrect && analysis.TargetTimely {
			analysis.Score += float64(c.timelyTargetWeight) / float64(c.weightDenominator)
		}
		if analysis.SourceTimely {
			analysis.Score += float64(c.timelySourceWeight) / float64(c.weightDenominator)
		}
		if analysis.HeadCorrect && analysis.HeadTimely {
			analysis.Score += float64(c.timelyHeadWeight) / float64(c.weightDenominator)
		}
		analysis.Value = analysis.Score * float64(analysis.NewVotes)
		c.analysis.Value += analysis.Value

		c.analysis.Attestations[i] = analysis
	}

	return nil
}

func (c *command) fetchParents(ctx context.Context, block *spec.VersionedSignedBeaconBlock, minSlot phase0.Slot) error {
	parentRoot, err := block.ParentRoot()
	if err != nil {
		return err
	}
	root, err := block.Root()
	if err != nil {
		panic(err)
	}
	slot, err := block.Slot()
	if err != nil {
		panic(err)
	}
	if c.debug {
		fmt.Printf("Parent root of %#x@%d is %#x\n", root, slot, parentRoot)
	}

	// Obtain the parent block.
	parentBlockResponse, err := c.blocksProvider.SignedBeaconBlock(ctx, &api.SignedBeaconBlockOpts{
		Block: fmt.Sprintf("%#x", parentRoot),
	})
	if err != nil {
		var apiError *api.Error
		if errors.As(err, &apiError) && apiError.StatusCode == http.StatusNotFound {
			return errors.New("empty beacon block")
		}
		return err
	}
	parentBlock := parentBlockResponse.Data
	if parentBlock == nil {
		return fmt.Errorf("unable to obtain parent block %s", parentBlock)
	}

	parentSlot, err := parentBlock.Slot()
	if err != nil {
		return err
	}
	if parentSlot < minSlot {
		return nil
	}

	if err := c.processParentBlock(ctx, parentBlock, minSlot); err != nil {
		return err
	}

	return c.fetchParents(ctx, parentBlock, minSlot)
}

func (c *command) processParentBlock(ctx context.Context, block *spec.VersionedSignedBeaconBlock, minSlot phase0.Slot) error {
	attestations, err := block.Attestations()
	if err != nil {
		return err
	}
	slot, err := block.Slot()
	if err != nil {
		return err
	}
	if c.debug {
		fmt.Printf("Processing block %d\n", slot)
	}

	for i, attestation := range attestations {
		root, err := attestation.HashTreeRoot()
		if err != nil {
			return err
		}
		c.priorAttestations[fmt.Sprintf("%#x", root)] = &attestationDataInfo{
			Block: slot,
			Index: i,
		}

		attestationData, err := attestation.Data()
		if err != nil {
			return errors.Wrap(err, "failed to obtain attestation data")
		}
		if attestationData.Slot < minSlot {
			// Votes older than the analysis window cannot affect the result.
			continue
		}
		aggregationBits, err := attestation.AggregationBits()
		if err != nil {
			return errors.Wrap(err, "failed to obtain attestation aggregation bits")
		}

		positions, err := c.votePositions(ctx, attestation)
		if err != nil {
			return err
		}
		for j, position := range positions {
			if aggregationBits.BitAt(uint64(j)) {
				setVote(c.votes, attestationData.Slot, position)
			}
		}
	}

	return nil
}

// votePosition is the position of a single vote within its committee.
type votePosition struct {
	committee     phase0.CommitteeIndex
	offset        uint64
	committeeSize uint64
}

// votePositions provides the committee and offset within that committee for each bit of the
// attestation's aggregation bits.
func (c *command) votePositions(ctx context.Context, attestation *spec.VersionedAttestation) ([]votePosition, error) {
	attestationData, err := attestation.Data()
	if err != nil {
		return nil, errors.Wrap(err, "failed to obtain attestation data")
	}
	aggregationBits, err := attestation.AggregationBits()
	if err != nil {
		return nil, errors.Wrap(err, "failed to obtain attestation aggregation bits")
	}
	bits := aggregationBits.Len()

	if attestation.Version < spec.DataVersionElectra {
		// The aggregation bits cover the single committee in the attestation data.
		positions := make([]votePosition, bits)
		for i := range bits {
			positions[i] = votePosition{committee: attestationData.Index, offset: i, committeeSize: bits}
		}

		return positions, nil
	}

	// From Electra the attestation data index is not a committee index (in Gloas it is a payload vote),
	// and the aggregation bits cover each committee set in the committee bits in turn.
	committeeBits, err := attestation.CommitteeBits()
	if err != nil {
		return nil, errors.Wrap(err, "failed to obtain attestation committee bits")
	}
	sizes, err := c.committeeSizesAtSlot(ctx, attestationData.Slot)
	if err != nil {
		return nil, err
	}
	positions := make([]votePosition, 0, bits)
	for _, index := range committeeBits.BitIndices() {
		committee := phase0.CommitteeIndex(index)
		size, exists := sizes[committee]
		if !exists {
			return nil, fmt.Errorf("no information for committee %d at slot %d", committee, attestationData.Slot)
		}
		for offset := range size {
			positions = append(positions, votePosition{committee: committee, offset: offset, committeeSize: size})
		}
	}
	if uint64(len(positions)) != bits {
		return nil, fmt.Errorf("committee bits cover %d validators but aggregation bits cover %d", len(positions), bits)
	}

	return positions, nil
}

// committeeSizesAtSlot provides the size of each committee at the given slot.
// Committee sizes are calculated as per the spec from the number of active validators in the slot's epoch.
func (c *command) committeeSizesAtSlot(ctx context.Context, slot phase0.Slot) (map[phase0.CommitteeIndex]uint64, error) {
	if sizes, exists := c.committeeSizes[slot]; exists {
		return sizes, nil
	}

	epoch := c.chainTime.SlotToEpoch(slot)
	active, err := c.activeValidatorsAtEpoch(ctx, epoch)
	if err != nil {
		return nil, err
	}
	sizes := calcCommitteeSizes(active, c.chainTime.SlotsPerEpoch(), c.targetCommitteeSize, c.maxCommitteesPerSlot, uint64(slot)%c.chainTime.SlotsPerEpoch())
	c.committeeSizes[slot] = sizes

	return sizes, nil
}

// calcCommitteeSizes calculates the size of each committee in a slot given the number of active validators in the epoch.
func calcCommitteeSizes(active uint64,
	slotsPerEpoch uint64,
	targetCommitteeSize uint64,
	maxCommitteesPerSlot uint64,
	slotInEpoch uint64,
) map[phase0.CommitteeIndex]uint64 {
	committeesPerSlot := max(1, min(maxCommitteesPerSlot, active/slotsPerEpoch/targetCommitteeSize))
	committeesPerEpoch := committeesPerSlot * slotsPerEpoch

	sizes := make(map[phase0.CommitteeIndex]uint64, committeesPerSlot)
	for index := range committeesPerSlot {
		position := slotInEpoch*committeesPerSlot + index
		sizes[phase0.CommitteeIndex(index)] = active*(position+1)/committeesPerEpoch - active*position/committeesPerEpoch
	}

	return sizes
}

// activeValidatorsAtEpoch provides the number of validators that were active at the given epoch.
// This uses the head state, as activation and exit epochs of past epochs do not change.
func (c *command) activeValidatorsAtEpoch(ctx context.Context, epoch phase0.Epoch) (uint64, error) {
	if active, exists := c.activeValidators[epoch]; exists {
		return active, nil
	}

	if c.validators == nil {
		response, err := c.validatorsProvider.Validators(ctx, &api.ValidatorsOpts{ //nolint:exhaustruct_v5
			State: "head",
		})
		if err != nil {
			return 0, errors.Wrap(err, "failed to obtain validators")
		}
		c.validators = response.Data
	}

	active := uint64(0)
	for _, validator := range c.validators {
		if validator.Validator.ActivationEpoch <= epoch && epoch < validator.Validator.ExitEpoch {
			active++
		}
	}
	c.activeValidators[epoch] = active

	return active, nil
}

func hasVote(votes map[phase0.Slot]map[phase0.CommitteeIndex]bitfield.Bitlist, slot phase0.Slot, position votePosition) bool {
	committeeVotes, exists := votes[slot][position.committee]
	if !exists {
		return false
	}

	return committeeVotes.BitAt(position.offset)
}

func setVote(votes map[phase0.Slot]map[phase0.CommitteeIndex]bitfield.Bitlist, slot phase0.Slot, position votePosition) {
	if _, exists := votes[slot]; !exists {
		votes[slot] = make(map[phase0.CommitteeIndex]bitfield.Bitlist)
	}
	if _, exists := votes[slot][position.committee]; !exists {
		votes[slot][position.committee] = bitfield.NewBitlist(position.committeeSize)
	}
	votes[slot][position.committee].SetBitAt(position.offset, true)
}

func (c *command) setup(ctx context.Context) error {
	var err error

	// Connect to the client.
	c.eth2Client, err = util.ConnectToBeaconNode(ctx, &util.ConnectOpts{
		Address:       c.connection,
		Timeout:       c.timeout,
		AllowInsecure: c.allowInsecureConnections,
		LogFallback:   !c.quiet,
	})
	if err != nil {
		return errors.Wrap(err, "failed to connect to beacon node")
	}

	c.chainTime, err = standardchaintime.New(ctx,
		standardchaintime.WithSpecProvider(c.eth2Client.(eth2client.SpecProvider)),
		standardchaintime.WithGenesisProvider(c.eth2Client.(eth2client.GenesisProvider)),
	)
	if err != nil {
		return errors.Wrap(err, "failed to set up chaintime service")
	}

	// Obtain the number of active validators.
	var isProvider bool
	c.blocksProvider, isProvider = c.eth2Client.(eth2client.SignedBeaconBlockProvider)
	if !isProvider {
		return errors.New("connection does not provide signed beacon block information")
	}
	c.blockHeadersProvider, isProvider = c.eth2Client.(eth2client.BeaconBlockHeadersProvider)
	if !isProvider {
		return errors.New("connection does not provide beacon block header information")
	}

	c.validatorsProvider, isProvider = c.eth2Client.(eth2client.ValidatorsProvider)
	if !isProvider {
		return errors.New("connection does not provide validator information")
	}

	specProvider, isProvider := c.eth2Client.(eth2client.SpecProvider)
	if !isProvider {
		return errors.New("connection does not provide spec information")
	}

	specResponse, err := specProvider.Spec(ctx, &api.SpecOpts{})
	if err != nil {
		return errors.Wrap(err, "failed to obtain spec")
	}

	tmp, exists := specResponse.Data["TIMELY_SOURCE_WEIGHT"]
	if !exists {
		// Set a default value based on the Altair spec.
		tmp = uint64(14)
	}
	var ok bool
	c.timelySourceWeight, ok = tmp.(uint64)
	if !ok {
		return errors.New("TIMELY_SOURCE_WEIGHT of unexpected type")
	}

	tmp, exists = specResponse.Data["TIMELY_TARGET_WEIGHT"]
	if !exists {
		// Set a default value based on the Altair spec.
		tmp = uint64(26)
	}
	c.timelyTargetWeight, ok = tmp.(uint64)
	if !ok {
		return errors.New("TIMELY_TARGET_WEIGHT of unexpected type")
	}

	tmp, exists = specResponse.Data["TIMELY_HEAD_WEIGHT"]
	if !exists {
		// Set a default value based on the Altair spec.
		tmp = uint64(14)
	}
	c.timelyHeadWeight, ok = tmp.(uint64)
	if !ok {
		return errors.New("TIMELY_HEAD_WEIGHT of unexpected type")
	}

	tmp, exists = specResponse.Data["SYNC_REWARD_WEIGHT"]
	if !exists {
		// Set a default value based on the Altair spec.
		tmp = uint64(2)
	}
	c.syncRewardWeight, ok = tmp.(uint64)
	if !ok {
		return errors.New("SYNC_REWARD_WEIGHT of unexpected type")
	}

	tmp, exists = specResponse.Data["PROPOSER_WEIGHT"]
	if !exists {
		// Set a default value based on the Altair spec.
		tmp = uint64(8)
	}
	c.proposerWeight, ok = tmp.(uint64)
	if !ok {
		return errors.New("PROPOSER_WEIGHT of unexpected type")
	}

	tmp, exists = specResponse.Data["WEIGHT_DENOMINATOR"]
	if !exists {
		// Set a default value based on the Altair spec.
		tmp = uint64(64)
	}
	c.weightDenominator, ok = tmp.(uint64)
	if !ok {
		return errors.New("WEIGHT_DENOMINATOR of unexpected type")
	}

	c.targetCommitteeSize, ok = specResponse.Data["TARGET_COMMITTEE_SIZE"].(uint64)
	if !ok {
		return errors.New("TARGET_COMMITTEE_SIZE missing or of unexpected type")
	}
	c.maxCommitteesPerSlot, ok = specResponse.Data["MAX_COMMITTEES_PER_SLOT"].(uint64)
	if !ok {
		return errors.New("MAX_COMMITTEES_PER_SLOT missing or of unexpected type")
	}
	return nil
}

func (c *command) calcHeadCorrect(ctx context.Context, attestation *spec.VersionedAttestation) (bool, error) {
	attestationData, err := attestation.Data()
	if err != nil {
		return false, errors.Wrap(err, "failed to obtain attestation data")
	}

	slot := attestationData.Slot
	root, exists := c.headRoots[slot]
	if !exists {
		for {
			response, err := c.blockHeadersProvider.BeaconBlockHeader(ctx, &api.BeaconBlockHeaderOpts{
				Block: fmt.Sprintf("%d", slot),
			})
			if err != nil {
				var apiError *api.Error
				if errors.As(err, &apiError) && apiError.StatusCode == http.StatusNotFound {
					if c.debug {
						fmt.Printf("No block available for slot %d, assuming not in canonical chain", slot)
					}
					return false, nil
				}
				return false, err
			}
			if response.Data == nil {
				// No block.
				slot--
				continue
			}
			if !response.Data.Canonical {
				// Not canonical.
				slot--
				continue
			}
			c.headRoots[slot] = response.Data.Root
			root = response.Data.Root
			break
		}
	}

	return bytes.Equal(root[:], attestationData.BeaconBlockRoot[:]), nil
}

func (c *command) calcTargetCorrect(ctx context.Context, attestation *spec.VersionedAttestation) (bool, error) {
	attestationData, err := attestation.Data()
	if err != nil {
		return false, errors.Wrap(err, "failed to obtain attestation data")
	}

	root, exists := c.targetRoots[attestationData.Slot]
	if !exists {
		// Start with first slot of the target epoch.
		slot := c.chainTime.FirstSlotOfEpoch(attestationData.Target.Epoch)
		for {
			response, err := c.blockHeadersProvider.BeaconBlockHeader(ctx, &api.BeaconBlockHeaderOpts{
				Block: fmt.Sprintf("%d", slot),
			})
			if err != nil {
				var apiError *api.Error
				if errors.As(err, &apiError) && apiError.StatusCode == http.StatusNotFound {
					if c.debug {
						fmt.Printf("No block available for slot %d, assuming not in canonical chain", slot)
					}
					return false, nil
				}
			}
			if response.Data == nil {
				// No block.
				slot--
				continue
			}
			if !response.Data.Canonical {
				// Not canonical.
				slot--
				continue
			}
			c.targetRoots[attestationData.Slot] = response.Data.Root
			root = response.Data.Root
			break
		}
	}
	return bytes.Equal(root[:], attestationData.Target.Root[:]), nil
}

func (c *command) analyzeSyncCommittees(_ context.Context, block *spec.VersionedSignedBeaconBlock) error {
	c.analysis.SyncCommitee = &syncCommitteeAnalysis{}
	switch block.Version {
	case spec.DataVersionPhase0:
		return nil
	case spec.DataVersionAltair:
		c.analysis.SyncCommitee.Contributions = int(block.Altair.Message.Body.SyncAggregate.SyncCommitteeBits.Count())
		c.analysis.SyncCommitee.PossibleContributions = int(block.Altair.Message.Body.SyncAggregate.SyncCommitteeBits.Len())
		c.analysis.SyncCommitee.Score = float64(c.syncRewardWeight) / float64(c.weightDenominator)
		c.analysis.SyncCommitee.Value = c.analysis.SyncCommitee.Score * float64(c.analysis.SyncCommitee.Contributions)
		c.analysis.Value += c.analysis.SyncCommitee.Value
		return nil
	case spec.DataVersionBellatrix:
		c.analysis.SyncCommitee.Contributions = int(block.Bellatrix.Message.Body.SyncAggregate.SyncCommitteeBits.Count())
		c.analysis.SyncCommitee.PossibleContributions = int(block.Bellatrix.Message.Body.SyncAggregate.SyncCommitteeBits.Len())
		c.analysis.SyncCommitee.Score = float64(c.syncRewardWeight) / float64(c.weightDenominator)
		c.analysis.SyncCommitee.Value = c.analysis.SyncCommitee.Score * float64(c.analysis.SyncCommitee.Contributions)
		c.analysis.Value += c.analysis.SyncCommitee.Value
		return nil
	case spec.DataVersionCapella:
		c.analysis.SyncCommitee.Contributions = int(block.Capella.Message.Body.SyncAggregate.SyncCommitteeBits.Count())
		c.analysis.SyncCommitee.PossibleContributions = int(block.Capella.Message.Body.SyncAggregate.SyncCommitteeBits.Len())
		c.analysis.SyncCommitee.Score = float64(c.syncRewardWeight) / float64(c.weightDenominator)
		c.analysis.SyncCommitee.Value = c.analysis.SyncCommitee.Score * float64(c.analysis.SyncCommitee.Contributions)
		c.analysis.Value += c.analysis.SyncCommitee.Value
		return nil
	case spec.DataVersionDeneb:
		c.analysis.SyncCommitee.Contributions = int(block.Deneb.Message.Body.SyncAggregate.SyncCommitteeBits.Count())
		c.analysis.SyncCommitee.PossibleContributions = int(block.Deneb.Message.Body.SyncAggregate.SyncCommitteeBits.Len())
		c.analysis.SyncCommitee.Score = float64(c.syncRewardWeight) / float64(c.weightDenominator)
		c.analysis.SyncCommitee.Value = c.analysis.SyncCommitee.Score * float64(c.analysis.SyncCommitee.Contributions)
		c.analysis.Value += c.analysis.SyncCommitee.Value
		return nil
	case spec.DataVersionElectra:
		c.analysis.SyncCommitee.Contributions = int(block.Electra.Message.Body.SyncAggregate.SyncCommitteeBits.Count())
		c.analysis.SyncCommitee.PossibleContributions = int(block.Electra.Message.Body.SyncAggregate.SyncCommitteeBits.Len())
		c.analysis.SyncCommitee.Score = float64(c.syncRewardWeight) / float64(c.weightDenominator)
		c.analysis.SyncCommitee.Value = c.analysis.SyncCommitee.Score * float64(c.analysis.SyncCommitee.Contributions)
		c.analysis.Value += c.analysis.SyncCommitee.Value
		return nil
	case spec.DataVersionFulu:
		c.analysis.SyncCommitee.Contributions = int(block.Fulu.Message.Body.SyncAggregate.SyncCommitteeBits.Count())
		c.analysis.SyncCommitee.PossibleContributions = int(block.Fulu.Message.Body.SyncAggregate.SyncCommitteeBits.Len())
		c.analysis.SyncCommitee.Score = float64(c.syncRewardWeight) / float64(c.weightDenominator)
		c.analysis.SyncCommitee.Value = c.analysis.SyncCommitee.Score * float64(c.analysis.SyncCommitee.Contributions)
		c.analysis.Value += c.analysis.SyncCommitee.Value
		return nil
	case spec.DataVersionGloas:
		c.analysis.SyncCommitee.Contributions = int(block.Gloas.Message.Body.SyncAggregate.SyncCommitteeBits.Count())
		c.analysis.SyncCommitee.PossibleContributions = int(block.Gloas.Message.Body.SyncAggregate.SyncCommitteeBits.Len())
		c.analysis.SyncCommitee.Score = float64(c.syncRewardWeight) / float64(c.weightDenominator)
		c.analysis.SyncCommitee.Value = c.analysis.SyncCommitee.Score * float64(c.analysis.SyncCommitee.Contributions)
		c.analysis.Value += c.analysis.SyncCommitee.Value
		return nil
	default:
		return fmt.Errorf("unsupported block version %d", block.Version)
	}
}
