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
	"encoding/json"
	"fmt"
	"strings"

	spec "github.com/attestantio/go-eth2-client/spec/phase0"
)

type dataOut struct {
	raw                   bool
	account               string
	pubKey                spec.BLSPubKey
	withdrawalCredentials []byte
	amount                spec.Gwei
	signature             spec.BLSSignature
	forkVersion           spec.Version
}

type jsonDeposit struct {
	Name                  string `json:"name"`
	Account               string `json:"account"`
	PubKey                string `json:"pubkey"`
	WithdrawalCredentials string `json:"withdrawal_credentials"`
	Signature             string `json:"signature"`
	Amount                uint64 `json:"amount"`
	ForkVersion           string `json:"fork_version"`
}

func output(data []*dataOut) (string, error) {
	outputs := make([]string, 0, len(data))
	for _, datum := range data {
		if datum.raw {
			// Calldata for the builder deposit contract defined in https://eips.ethereum.org/EIPS/eip-8282
			outputs = append(outputs, fmt.Sprintf(`"0x%x%x%016x%x"`,
				datum.pubKey,
				datum.withdrawalCredentials,
				uint64(datum.amount),
				datum.signature,
			))
			continue
		}
		jsonOut, err := json.Marshal(&jsonDeposit{
			Name:                  fmt.Sprintf("Deposit for %s", datum.account),
			Account:               datum.account,
			PubKey:                fmt.Sprintf("%#x", datum.pubKey),
			WithdrawalCredentials: fmt.Sprintf("%#x", datum.withdrawalCredentials),
			Signature:             fmt.Sprintf("%#x", datum.signature),
			Amount:                uint64(datum.amount),
			ForkVersion:           fmt.Sprintf("%#x", datum.forkVersion),
		})
		if err != nil {
			return "", err
		}
		outputs = append(outputs, string(jsonOut))
	}

	return fmt.Sprintf("[%s]", strings.Join(outputs, ",")), nil
}
