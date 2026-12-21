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
	"math/big"
	"os"
	"strings"
	"time"

	spec "github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/pkg/errors"
	"github.com/spf13/viper"
	ethdoutil "github.com/wealdtech/ethdo/util"
	e2types "github.com/wealdtech/go-eth2-types/v2"
	e2wtypes "github.com/wealdtech/go-eth2-wallet-types/v2"
	string2eth "github.com/wealdtech/go-string2eth"
)

// builderDepositDomainType is DOMAIN_BUILDER_DEPOSIT, defined in https://eips.ethereum.org/EIPS/eip-7732
var builderDepositDomainType = e2types.DomainType{0x0e, 0x00, 0x00, 0x00}

type dataIn struct {
	debug             bool
	raw               bool
	timeout           time.Duration
	withdrawalAddress string
	amount            spec.Gwei
	builderWallet     e2wtypes.Wallet
	builderAccount    e2wtypes.Account
	forkVersion       *spec.Version
	domain            *spec.Domain
	passphrases       []string
}

func input() (*dataIn, error) {
	//nolint:exhaustruct_v5
	data := &dataIn{
		debug:       viper.GetBool("debug"),
		raw:         viper.GetBool("raw"),
		forkVersion: &spec.Version{},
		domain:      &spec.Domain{},
	}

	if viper.GetString("builderaccount") == "" {
		return nil, errors.New("builder account is required")
	}

	if viper.GetDuration("timeout") == 0 {
		return nil, errors.New("timeout is required")
	}
	data.timeout = viper.GetDuration("timeout")

	ctx, cancel := context.WithTimeout(context.Background(), data.timeout)
	defer cancel()
	var err error
	data.builderWallet, data.builderAccount, err = ethdoutil.WalletAndAccountFromPath(ctx, viper.GetString("builderaccount"))
	if err != nil {
		return nil, errors.Wrap(err, "failed to obtain builder account")
	}

	data.passphrases = ethdoutil.GetPassphrases()

	data.withdrawalAddress = viper.GetString("withdrawaladdress")
	if data.withdrawalAddress == "" {
		return nil, errors.New("withdrawal address is required")
	}

	if viper.GetString("depositvalue") == "" {
		return nil, errors.New("deposit value is required")
	}
	wei, err := string2eth.StringToWei(viper.GetString("depositvalue"))
	if err != nil {
		return nil, errors.Wrap(err, "deposit value is invalid")
	}
	gweiMultiplier := big.NewInt(1_000_000_000)
	gwei, remainder := new(big.Int).QuoRem(wei, gweiMultiplier, new(big.Int))
	if remainder.Sign() != 0 {
		return nil, errors.New("deposit value must be a whole number of Gwei")
	}
	if !gwei.IsUint64() {
		return nil, errors.New("deposit value is too large")
	}
	data.amount = spec.Gwei(gwei.Uint64())

	// Default to mainnet.
	if viper.GetString("forkversion") != "" {
		forkVersion, err := hex.DecodeString(strings.TrimPrefix(viper.GetString("forkversion"), "0x"))
		if err != nil {
			return nil, errors.Wrap(err, "failed to decode fork version")
		}
		if len(forkVersion) != 4 {
			return nil, errors.New("fork version must be exactly 4 bytes in length")
		}
		copy(data.forkVersion[:], forkVersion)
	}

	copy(data.domain[:], e2types.Domain(builderDepositDomainType, data.forkVersion[:], e2types.ZeroGenesisValidatorsRoot))
	if data.debug && !viper.GetBool("quiet") {
		fmt.Fprintf(os.Stderr, "Deposit domain is %#x\n", builderDepositDomainType)
		fmt.Fprintf(os.Stderr, "Fork version is %#x\n", *data.forkVersion)
		fmt.Fprintf(os.Stderr, "Signature domain is %#x\n", *data.domain)
	}

	return data, nil
}
