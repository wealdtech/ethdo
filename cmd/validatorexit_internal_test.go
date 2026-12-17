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
	"os"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestCustomSpecSupportFlagScope(t *testing.T) {
	for _, args := range [][]string{
		{"validator", "info"},
		{"chain", "info"},
		{"block", "info"},
	} {
		t.Run(args[0]+" "+args[1], func(t *testing.T) {
			leaf, flags, err := RootCmd.Find(append(args, "--custom-spec-support"))
			require.NoError(t, err)
			require.Equal(t, "ethdo "+args[0]+" "+args[1], leaf.CommandPath())
			require.ErrorContains(t, leaf.ParseFlags(flags), "unknown flag: --custom-spec-support")
		})
	}
}

func TestValidatorExitCustomSpecSupportInputs(t *testing.T) {
	registry := viper.GetViper()
	previousRegistry := *registry
	logLevel := zerolog.GlobalLevel()
	t.Cleanup(func() {
		*registry = previousRegistry
		zerolog.SetGlobalLevel(logLevel)
	})

	for _, test := range []struct {
		name   string
		config string
		env    string
		flag   string
		want   bool
	}{
		{name: "default off", config: "{}"},
		{name: "config on", config: "custom-spec-support: true", want: true},
		{name: "env overrides config", config: "custom-spec-support: false", env: "true", want: true},
		{name: "flag on", config: "{}", flag: "--custom-spec-support", want: true},
		{name: "flag overrides env and config", config: "custom-spec-support: true", env: "true", flag: "--custom-spec-support=false"},
	} {
		t.Run(test.name, func(t *testing.T) {
			*registry = *viper.New()
			previousConfig := cfgFile
			cfgFile = filepath.Join(t.TempDir(), "ethdo.yaml")
			t.Cleanup(func() { cfgFile = previousConfig })
			require.NoError(t, os.WriteFile(cfgFile, []byte(test.config), 0o600))
			t.Setenv("ETHDO_CUSTOM_SPEC_SUPPORT", test.env)
			initConfig()

			args := []string{"validator", "exit"}
			if test.flag != "" {
				args = append(args, test.flag)
			}
			leaf, flags, err := RootCmd.Find(args)
			require.NoError(t, err)
			require.Same(t, validatorExitCmd, leaf)
			flag := leaf.Flags().Lookup("custom-spec-support")
			require.NotNil(t, flag)
			t.Cleanup(func() {
				require.NoError(t, flag.Value.Set(flag.DefValue))
				flag.Changed = false
			})
			require.NoError(t, leaf.ParseFlags(flags))
			viper.Set("remote", "test") // Skip local wallet store setup.
			require.NoError(t, persistentPreRunE(leaf, nil))
			require.Equal(t, test.want, viper.GetBool("custom-spec-support"))
		})
	}
}
