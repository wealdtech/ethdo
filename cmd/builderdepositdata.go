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

package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	builderdepositdata "github.com/wealdtech/ethdo/cmd/builder/depositdata"
)

//nolint:exhaustruct_v5
var builderDepositDataCmd = &cobra.Command{
	Use:   "depositdata",
	Short: "Generate deposit data for a builder",
	Long: `Generate data for registering a builder through the builder deposit contract.  For example:

    ethdo builder depositdata --builderaccount=primary/builder --withdrawaladdress=0x00000000219ab540356cBB839Cbe05303d7705Fa --depositvalue="1 Ether"

The information generated can be used to create a transaction to the builder deposit contract.

Note that this is builder-only; "ethdo deposit verify" does not support it. The transaction must also attach the signed amount plus the contract's current fee.

In quiet mode this will return 0 if the data can be generated correctly, otherwise 1.`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		res, err := builderdepositdata.Run(cmd)
		if err != nil {
			return err
		}
		if viper.GetBool("quiet") {
			return nil
		}
		fmt.Println(res)
		return nil
	},
}

func init() {
	builderCmd.AddCommand(builderDepositDataCmd)
	builderDepositDataCmd.Flags().String("builderaccount", "", "Account carrying out the building")
	builderDepositDataCmd.Flags().String("withdrawaladdress", "", "Ethereum 1 address of the account to which the builder funds will be withdrawn")
	builderDepositDataCmd.Flags().String("depositvalue", "", "Value of the amount to be deposited")
	builderDepositDataCmd.Flags().Bool("raw", false, "Print raw calldata for the builder deposit contract")
	builderDepositDataCmd.Flags().String("forkversion", "", "Use a hard-coded fork version (default is to use mainnet value)")
}

func builderDepositdataBindings(cmd *cobra.Command) {
	if err := viper.BindPFlag("builderaccount", cmd.Flags().Lookup("builderaccount")); err != nil {
		panic(err)
	}
	if err := viper.BindPFlag("withdrawaladdress", cmd.Flags().Lookup("withdrawaladdress")); err != nil {
		panic(err)
	}
	if err := viper.BindPFlag("depositvalue", cmd.Flags().Lookup("depositvalue")); err != nil {
		panic(err)
	}
	if err := viper.BindPFlag("raw", cmd.Flags().Lookup("raw")); err != nil {
		panic(err)
	}
	if err := viper.BindPFlag("forkversion", cmd.Flags().Lookup("forkversion")); err != nil {
		panic(err)
	}
}
