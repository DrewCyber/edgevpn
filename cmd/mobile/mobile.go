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

// Package mobile provides Android/iOS bindings for EdgeVPN
package mobile

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ipfs/go-log"
	log2 "github.com/ipfs/go-log/v2"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/metrics"
	"github.com/libp2p/go-libp2p/core/network"
	edgevpnapi "github.com/mudler/edgevpn/api"
	"github.com/mudler/edgevpn/pkg/blockchain"
	"github.com/mudler/edgevpn/pkg/logger"
	node "github.com/mudler/edgevpn/pkg/node"
	"github.com/mudler/edgevpn/pkg/services"
	"github.com/mudler/edgevpn/pkg/vpn"
	"github.com/peterbourgon/diskv"
)

var (
	currentNode    *node.Node
	cancelFunc     context.CancelFunc
	mu             sync.Mutex
	logListener    LogListener
	bwCounter      *metrics.BandwidthCounter
	currentLogger  *logger.Logger
	logReader      *os.File
	logWriter      *os.File
	originalStdout *os.File
	originalStderr *os.File
)

// LogListener is the interface for receiving log callbacks from EdgeVPN
// This is compatible with gomobile bind
type LogListener interface {
	OnLog(line string)
}

// SetLogListener sets a callback to receive log messages from EdgeVPN
// This must be called before Start() to capture all logs
func SetLogListener(listener LogListener) {
	mu.Lock()
	defer mu.Unlock()
	logListener = listener
}

// startLogForwarding redirects stdout/stderr and forwards all log output to LogListener
func startLogForwarding(listener LogListener) {
	if listener == nil {
		return
	}

	// Create pipe for capturing stdout/stderr
	r, w, err := os.Pipe()
	if err != nil {
		return
	}

	logReader = r
	logWriter = w

	// Save original stdout/stderr
	originalStdout = os.Stdout
	originalStderr = os.Stderr

	// Redirect stdout/stderr to our pipe
	os.Stdout = w
	os.Stderr = w

	// Start goroutine to read from pipe and forward to listener
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if err != nil {
				return
			}
			if n > 0 {
				logLine := strings.TrimSpace(string(buf[:n]))
				if logLine != "" {
					listener.OnLog(logLine)
				}
			}
		}
	}()
}

// stopLogForwarding restores original stdout/stderr
func stopLogForwarding() {
	if originalStdout != nil {
		os.Stdout = originalStdout
		os.Stderr = originalStderr
	}
	if logWriter != nil {
		logWriter.Close()
	}
	if logReader != nil {
		logReader.Close()
	}
}

// Start initializes and starts EdgeVPN with the given configuration
// Parameters:
//   - token: Base64 encoded network token (from edgevpn -g -b)
//   - dhcp: Enable DHCP for automatic IP assignment
//   - api: Enable API server for status inspection
//   - fd: File descriptor from Android VpnService (or -1 to skip VPN)
//   - dataDir: Directory for storing state (leases, blockchain, etc.)
//   - address: VPN interface address in CIDR notation (e.g., "10.1.0.1/24")
//
// Returns empty string on success, error message on failure
func Start(token string, dhcp bool, api bool, fd int64, dataDir string, address string) string {
	mu.Lock()
	defer mu.Unlock()

	if currentNode != nil {
		return "EdgeVPN is already running. Call Stop() first."
	}

	// Start log forwarding BEFORE creating logger to capture all output
	startLogForwarding(logListener)

	// Set global log level for all subsystems (config, node, vpn, etc.)
	// This ensures all internal EdgeVPN logs are captured
	lvl := log.LevelInfo
	log.SetAllLoggers(lvl)

	// Configure go-log v2 to write to stdout/stderr (which we're redirecting)
	// This captures logs from all internal subsystems
	log2.SetupLogging(log2.Config{
		Format: log2.JSONOutput,
		Stderr: true,
		Level:  log2.LevelInfo,
	})

	// Create logger with appropriate level
	currentLogger = logger.New(lvl)

	// Logging - forward all logs to Android UI via LogListener
	logMsg := "Starting EdgeVPN mobile..."
	currentLogger.Info(logMsg)
	if logListener != nil {
		logListener.OnLog(logMsg)
	}

	logMsg = fmt.Sprintf("Configuration - DHCP: %v, API: %v, FD: %d, DataDir: %s, Address: %s", dhcp, api, fd, dataDir, address)
	currentLogger.Info(logMsg)
	if logListener != nil {
		logListener.OnLog(logMsg)
	}

	// Ensure data directory exists
	if dataDir == "" {
		return "dataDir cannot be empty"
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return fmt.Sprintf("Failed to create data directory: %v", err)
	}

	// Parse token and create base node options
	var nodeOpts []node.Option
	var vpnOpts []vpn.Option

	// Add token configuration - FromBase64(mDNS, DHT, token, dht, mdns)
	// IMPORTANT: Disable mDNS on Android! VPN apps cannot read routing tables (permission denied)
	// mDNS requires local network interface discovery which needs netlink access
	// DHT-only discovery works fine and is more reliable for mobile/VPN scenarios
	nodeOpts = append(nodeOpts,
		node.FromBase64(false, true, token, nil, nil), // Disable mDNS, enable DHT only
		node.Logger(currentLogger),
		node.MaxMessageSize(2<<20), // 2MB max message size
	)

	// Set ledger state directory using DiskStore
	ledgerDir := filepath.Join(dataDir, "ledger")
	if err := os.MkdirAll(ledgerDir, 0700); err != nil {
		return fmt.Sprintf("Failed to create ledger directory: %v", err)
	}

	// Create diskv store for blockchain
	diskStore := diskv.New(diskv.Options{
		BasePath:     ledgerDir,
		CacheSizeMax: 1024 * 1024, // 1MB cache
	})
	nodeOpts = append(nodeOpts, node.WithStore(blockchain.NewDiskStore(diskStore)))

	// Add aliveness service (required for DHCP and egress)
	// healthcheck interval: 30s, scrub interval: 60s, max interval: 300s
	nodeOpts = append(nodeOpts,
		services.Alive(30*time.Second, 60*time.Second, 300*time.Second)...)

	// Configure VPN if file descriptor is provided
	if fd > 0 {
		logMsg := fmt.Sprintf("Configuring VPN with file descriptor %d", fd)
		currentLogger.Info(logMsg)
		if logListener != nil {
			logListener.OnLog(logMsg)
		}

		// VPN configuration
		vpnOpts = append(vpnOpts,
			vpn.WithFileDescriptor(int(fd)),
			vpn.WithInterfaceName("tun0"),
			vpn.WithInterfaceAddress(address),
			vpn.NetLinkBootstrap(false), // Don't try to configure interface (Android handles this)
			vpn.WithInterfaceMTU(1200),
			vpn.WithPacketMTU(1420),
			vpn.WithTimeout("30s"),
			vpn.WithConcurrency(1), // Single worker for battery efficiency
			vpn.WithChannelBufferSize(100),
			vpn.Logger(currentLogger),
		)

		// Add DHCP if enabled
		if dhcp {
			logMsg := "Enabling DHCP service"
			currentLogger.Info(logMsg)
			if logListener != nil {
				logListener.OnLog(logMsg)
			}
			leaseDir := filepath.Join(dataDir, "leases")
			if err := os.MkdirAll(leaseDir, 0700); err != nil {
				return fmt.Sprintf("Failed to create lease directory: %v", err)
			}

			dhcpNodeOpts, dhcpVpnOpts := vpn.DHCP(currentLogger, 15*time.Minute, leaseDir, address)
			nodeOpts = append(nodeOpts, dhcpNodeOpts...)
			vpnOpts = append(vpnOpts, dhcpVpnOpts...)
		}

		// Register VPN service
		opts, err := vpn.Register(vpnOpts...)
		if err != nil {
			return fmt.Sprintf("Failed to register VPN: %v", err)
		}
		nodeOpts = append(nodeOpts, opts...)
	} else {
		logMsg := "No file descriptor provided, starting without VPN"
		currentLogger.Info(logMsg)
		if logListener != nil {
			logListener.OnLog(logMsg)
		}
	}

	// Add bandwidth counter if API is enabled
	if api {
		logMsg := "Enabling API server"
		currentLogger.Info(logMsg)
		if logListener != nil {
			logListener.OnLog(logMsg)
		}
		bwCounter = metrics.NewBandwidthCounter()
		nodeOpts = append(nodeOpts, node.WithLibp2pAdditionalOptions(libp2p.BandwidthReporter(bwCounter)))
	}

	// Create the node
	e, err := node.New(nodeOpts...)
	if err != nil {
		return fmt.Sprintf("Failed to create node: %v", err)
	}

	currentNode = e
	logMsg = "EdgeVPN node created successfully"
	currentLogger.Info(logMsg)
	if logListener != nil {
		logListener.OnLog(logMsg)
	}

	// Create context with cancellation
	ctx, cancel := context.WithCancel(context.Background())
	cancelFunc = cancel

	// Allow transient connections
	ctx = network.WithAllowLimitedConn(ctx, "accept")

	// Start API server if enabled
	if api {
		logMsg := "Starting API server on 127.0.0.1:8080"
		currentLogger.Info(logMsg)
		if logListener != nil {
			logListener.OnLog(logMsg)
		}
		go func() {
			if err := edgevpnapi.API(ctx, "127.0.0.1:8080", 5*time.Second, 20*time.Second, e, bwCounter, false); err != nil {
				currentLogger.Errorf("API server error: %v", err)
				if logListener != nil {
					logListener.OnLog(fmt.Sprintf("ERROR: API server failed: %v", err))
				}
			}
		}()
	}

	// Start the node in a goroutine
	go func() {
		currentLogger.Info("Starting EdgeVPN node...")
		if logListener != nil {
			logListener.OnLog("EdgeVPN node starting...")
		}

		if err := e.Start(ctx); err != nil {
			currentLogger.Errorf("EdgeVPN node error: %v", err)
			if logListener != nil {
				logListener.OnLog(fmt.Sprintf("ERROR: EdgeVPN node failed: %v", err))
			}
		} else {
			currentLogger.Info("EdgeVPN node stopped gracefully")
			if logListener != nil {
				logListener.OnLog("EdgeVPN node stopped gracefully")
			}
		}
	}()

	currentLogger.Info("EdgeVPN started successfully")
	if logListener != nil {
		logListener.OnLog("EdgeVPN started successfully")
	}
	return ""
}

// Stop gracefully stops EdgeVPN and cleans up resources
// Returns empty string on success, error message on failure
func Stop() string {
	mu.Lock()
	defer mu.Unlock()

	if currentNode == nil {
		return "EdgeVPN is not running"
	}

	if currentLogger != nil {
		currentLogger.Info("Stopping EdgeVPN...")
		if logListener != nil {
			logListener.OnLog("Stopping EdgeVPN...")
		}
	}

	// Cancel context to stop all services
	if cancelFunc != nil {
		cancelFunc()
		cancelFunc = nil
	}

	// Give it a moment to clean up
	time.Sleep(500 * time.Millisecond)

	currentNode = nil
	bwCounter = nil

	if currentLogger != nil {
		currentLogger.Info("EdgeVPN stopped")
		if logListener != nil {
			logListener.OnLog("EdgeVPN stopped")
		}
	}

	// Stop log forwarding and restore stdout/stderr
	stopLogForwarding()

	return ""
}

// GetStatus returns the current status of EdgeVPN as a JSON string
// Returns JSON on success, error message on failure
func GetStatus() string {
	mu.Lock()
	defer mu.Unlock()

	if currentNode == nil {
		return `{"running": false}`
	}

	// Get peer count
	peerCount := len(currentNode.Host().Network().Peers())

	// Basic status info
	status := fmt.Sprintf(`{"running": true, "peers": %d}`, peerCount)
	return status
}

// GetVersion returns the EdgeVPN version string
func GetVersion() string {
	return "0.1.0-android"
}
