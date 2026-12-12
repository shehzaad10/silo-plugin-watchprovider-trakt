package main

import (
	"context"
	_ "embed"
	"fmt"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/manifest"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtime"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtimedefault"
	"github.com/Silo-Server/silo-plugin-watchprovider-trakt/provider"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

// version is set at build time with -ldflags "-X main.version=...".
var version string

//go:embed manifest.json
var manifestJSON []byte

// pluginRuntime receives installation-wide settings after process startup.
type pluginRuntime struct {
	runtimedefault.Server
	manifest *pluginv1.PluginManifest
	provider interface{ SetPlaybackDiagnostics(bool) }
}

func (s *pluginRuntime) GetManifest(context.Context, *pluginv1.GetManifestRequest) (*pluginv1.GetManifestResponse, error) {
	return &pluginv1.GetManifestResponse{Manifest: s.manifest}, nil
}

func (s *pluginRuntime) Configure(_ context.Context, req *pluginv1.ConfigureRequest) (*pluginv1.ConfigureResponse, error) {
	enabled := false
	seen := false
	for _, entry := range req.GetConfig() {
		if entry.GetKey() != "diagnostics" {
			continue
		}
		if seen {
			return nil, status.Error(codes.InvalidArgument, "duplicate diagnostics configuration")
		}
		seen = true
		for key, value := range entry.GetValue().GetFields() {
			if key != "playback" {
				return nil, status.Error(codes.InvalidArgument, "unknown diagnostics setting")
			}
			flag, ok := value.GetKind().(*structpb.Value_BoolValue)
			if !ok {
				return nil, status.Error(codes.InvalidArgument, "diagnostics.playback must be a boolean")
			}
			enabled = flag.BoolValue
		}
	}
	s.provider.SetPlaybackDiagnostics(enabled)
	return &pluginv1.ConfigureResponse{}, nil
}

func main() {
	m, err := manifest.LoadWithChecksum(manifestJSON, version)
	if err != nil {
		panic(fmt.Errorf("load manifest: %w", err))
	}
	server := provider.NewServer(nil, version)
	servers := runtime.CapabilityServers{
		Runtime:           &pluginRuntime{manifest: m, provider: server},
		WatchSyncProvider: server,
	}
	runtime.Serve(runtime.ServeConfig{
		Servers: servers,
		Plugins: runtime.DefaultPluginSetWithWatchSyncDeviceAuthorization(servers, server.DeviceAuthorization()),
	})
}
