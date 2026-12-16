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

package depositdata

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"

	spec "github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/pkg/errors"
	"github.com/wealdtech/ethdo/signing"
	ethdoutil "github.com/wealdtech/ethdo/util"
	util "github.com/wealdtech/go-eth2-util"
)

// minDepositAmount is the minimum builder deposit, in Gwei (BUILDER_MIN_DEPOSIT in EIP-8282).
const minDepositAmount = 1000000000

func process(data *dataIn) ([]*dataOut, error) {
	if data == nil {
		return nil, errors.New("no data")
	}

	if data.amount < minDepositAmount {
		return nil, errors.New("deposit value must be at least 1 Ether")
	}

	withdrawalCredentials, err := createWithdrawalCredentials(data.withdrawalAddress)
	if err != nil {
		return nil, err
	}

	results := make([]*dataOut, 0, len(data.builderAccounts))
	for _, builderAccount := range data.builderAccounts {
		builderPubKey, err := ethdoutil.BestPublicKey(builderAccount)
		if err != nil {
			return nil, errors.Wrap(err, "builder account does not provide a public key")
		}

		var pubKey spec.BLSPubKey
		copy(pubKey[:], builderPubKey.Marshal())
		depositMessage := &spec.DepositMessage{
			PublicKey:             pubKey,
			WithdrawalCredentials: withdrawalCredentials,
			Amount:                data.amount,
		}
		root, err := depositMessage.HashTreeRoot()
		if err != nil {
			return nil, errors.Wrap(err, "failed to generate deposit message root")
		}

		sig, err := signing.SignRoot(context.Background(), builderAccount, data.passphrases, root, *data.domain)
		if err != nil {
			return nil, errors.Wrap(err, "failed to sign deposit message")
		}

		results = append(results, &dataOut{
			raw:                   data.raw,
			account:               builderAccount.Name(),
			pubKey:                pubKey,
			withdrawalCredentials: withdrawalCredentials,
			amount:                data.amount,
			signature:             sig,
			forkVersion:           *data.forkVersion,
		})
	}

	return results, nil
}

// createWithdrawalCredentials creates builder withdrawal credentials for an Ethereum 1 address.
func createWithdrawalCredentials(address string) ([]byte, error) {
	addressBytes, err := hex.DecodeString(strings.TrimPrefix(address, "0x"))
	if err != nil {
		return nil, errors.Wrap(err, "failed to decode withdrawal address")
	}
	if len(addressBytes) != 20 {
		return nil, errors.New("withdrawal address must be exactly 20 bytes in length")
	}
	if checksummed := addressBytesToEIP55(addressBytes); checksummed != address {
		return nil, fmt.Errorf("withdrawal address checksum does not match (expected %s)", checksummed)
	}

	withdrawalCredentials := make([]byte, 32)
	withdrawalCredentials[0] = 0xb0 // BUILDER_WITHDRAWAL_PREFIX
	copy(withdrawalCredentials[12:32], addressBytes)

	return withdrawalCredentials, nil
}

// addressBytesToEIP55 converts a byte array in to an EIP-55 string format.
func addressBytesToEIP55(address []byte) string {
	bytes := []byte(hex.EncodeToString(address))
	hash := util.Keccak256(bytes)
	for i := 0; i < len(bytes); i++ {
		hashByte := hash[i/2]
		if i%2 == 0 {
			hashByte >>= 4
		} else {
			hashByte &= 0xf
		}
		if bytes[i] > '9' && hashByte > 7 {
			bytes[i] -= 32
		}
	}

	return fmt.Sprintf("0x%s", string(bytes))
}
