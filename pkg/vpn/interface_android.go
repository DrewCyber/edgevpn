//go:build android
// +build android

/*
Copyright © 2021-2022 Ettore Di Giacinto <mudler@mocaccino.org>
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
    http://www.apache.org/licenses/LICENSE-2.0
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package vpn

import (
	"fmt"
	"os"

	"github.com/mudler/water"
)

// createInterface creates a TUN interface from an Android VpnService file descriptor
// On Android, the VPN interface is created by VpnService.Builder.establish()
// which returns a file descriptor that we wrap into a water.Interface
func createInterface(c *Config) (*water.Interface, error) {
	if c.FileDescriptor <= 0 {
		return nil, fmt.Errorf("Android requires a valid file descriptor from VpnService (got %d)", c.FileDescriptor)
	}

	// Create os.File from the file descriptor
	file := os.NewFile(uintptr(c.FileDescriptor), c.InterfaceName)
	if file == nil {
		return nil, fmt.Errorf("failed to create file from descriptor %d", c.FileDescriptor)
	}

	// Wrap the file descriptor in a water.Interface
	// The Interface struct from water library just needs a ReadWriteCloser
	iface := &water.Interface{
		ReadWriteCloser: file,
	}

	return iface, nil
}

// prepareInterface is a no-op on Android
// All interface configuration (IP address, routes, MTU, DNS) must be done
// through VpnService.Builder BEFORE establishing the VPN connection
// The file descriptor we receive is already fully configured
func prepareInterface(c *Config) error {
	// No-op: Android VpnService.Builder handles all configuration
	return nil
}
