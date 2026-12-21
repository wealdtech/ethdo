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
	"encoding/json"
	"testing"

	spec "github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/stretchr/testify/require"
	e2types "github.com/wealdtech/go-eth2-types/v2"
	keystorev4 "github.com/wealdtech/go-eth2-wallet-encryptor-keystorev4"
	nd "github.com/wealdtech/go-eth2-wallet-nd/v2"
	scratch "github.com/wealdtech/go-eth2-wallet-store-scratch"
	e2wtypes "github.com/wealdtech/go-eth2-wallet-types/v2"
)

const testAddress = "0x00000000219ab540356cBB839Cbe05303d7705Fa"

// mismatchedAccount reports a public key other than the one that signs.
type mismatchedAccount struct {
	e2wtypes.Account
	pubKey e2types.PublicKey
}

func (a *mismatchedAccount) PublicKey() e2types.PublicKey { return a.pubKey }

func (a *mismatchedAccount) Sign(ctx context.Context, data []byte) (e2types.Signature, error) {
	return a.Account.(e2wtypes.AccountSigner).Sign(ctx, data)
}

// ctxAccount signs only if its context is live.
type ctxAccount struct {
	e2wtypes.Account
}

func (a *ctxAccount) Sign(ctx context.Context, data []byte) (e2types.Signature, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return a.Account.(e2wtypes.AccountSigner).Sign(ctx, data)
}

func testData(t *testing.T) (*dataIn, e2wtypes.Wallet, e2wtypes.Account) {
	t.Helper()
	store := scratch.New()
	require.NoError(t, e2types.InitBLS())
	wallet, err := nd.CreateWallet(context.Background(), "wallet", store, keystorev4.New())
	require.NoError(t, err)
	require.NoError(t, wallet.(e2wtypes.WalletLocker).Unlock(context.Background(), nil))
	account, err := wallet.(e2wtypes.WalletAccountCreator).CreateAccount(context.Background(), "builder", []byte("pass"))
	require.NoError(t, err)
	require.NoError(t, account.(e2wtypes.AccountLocker).Unlock(context.Background(), []byte("pass")))

	return &dataIn{
		withdrawalAddress: testAddress,
		amount:            minDepositAmount,
		builderWallet:     wallet,
		builderAccount:    account,
		forkVersion:       &spec.Version{},
		domain:            &spec.Domain{0x0e},
		passphrases:       []string{"pass"},
	}, wallet, account
}

func TestProcessSignatureVerification(t *testing.T) {
	data, _, _ := testData(t)
	res, err := process(context.Background(), data)
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Equal(t, "wallet/builder", res[0].account)

	other, err := e2types.GenerateBLSPrivateKey()
	require.NoError(t, err)
	data.builderAccount = &mismatchedAccount{Account: data.builderAccount, pubKey: other.PublicKey()}
	_, err = process(context.Background(), data)
	require.ErrorContains(t, err, "does not verify")
}

func TestProcessCancelledContext(t *testing.T) {
	data, _, _ := testData(t)
	data.builderAccount = &ctxAccount{Account: data.builderAccount}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := process(ctx, data)
	require.ErrorIs(t, err, context.Canceled)
}

func TestZeroWithdrawalAddress(t *testing.T) {
	_, err := createWithdrawalCredentials("0x0000000000000000000000000000000000000000")
	require.ErrorContains(t, err, "zero address")
}

func TestOutputJSONMetacharacters(t *testing.T) {
	name := `wal"let\/acc"ount`
	out, err := output([]*dataOut{{account: name, amount: 1000000000, withdrawalCredentials: make([]byte, 32)}})
	require.NoError(t, err)
	var decoded []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &decoded))
	require.Equal(t, name, decoded[0]["account"])
	require.Equal(t, "Deposit for "+name, decoded[0]["name"])
	require.EqualValues(t, 1000000000, decoded[0]["amount"])
}
