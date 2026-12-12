package main

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/manifest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

func loadManifest(t *testing.T) *pluginv1.PluginManifest {
	t.Helper()
	parsed, err := manifest.Load(manifestJSON)
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	return parsed
}

// Keep the existing community installation and capability identities. Changing
// display text must not redirect saved connections to another provider key.
func TestManifestIdentifiesTheTraktProvider(t *testing.T) {
	t.Parallel()
	parsed := loadManifest(t)
	if parsed.GetPluginId() != "silo.watchprovider.trakt.test" || parsed.GetCategory() != "Watch Providers" {
		t.Fatalf("plugin = %q in %q", parsed.GetPluginId(), parsed.GetCategory())
	}
	if parsed.GetPresentation().GetDisplayName() != "Trakt Watch Provider" {
		t.Fatalf("presentation name = %q", parsed.GetPresentation().GetDisplayName())
	}
	capabilities := parsed.GetCapabilities()
	if len(capabilities) != 1 {
		t.Fatalf("capabilities = %d, want 1", len(capabilities))
	}
	capability := capabilities[0]
	if capability.GetType() != "watch_sync_provider.v1" || capability.GetId() != "trakt-test" || capability.GetDisplayName() != "Trakt Watch Provider" {
		t.Fatalf("capability = %q %q %q", capability.GetType(), capability.GetId(), capability.GetDisplayName())
	}
	if len(capability.GetConfigSchema()) != 0 {
		t.Fatalf("connection config = %v; device-code providers take none", capability.GetConfigSchema())
	}
}

// The descriptor advertises what the built-in provider did.
func TestManifestAdvertisesTheBuiltInCapabilities(t *testing.T) {
	t.Parallel()
	descriptor := loadManifest(t).GetCapabilities()[0].GetWatchSyncProvider()
	flags := map[string]bool{
		"import_watched":    descriptor.GetImportWatched(),
		"import_progress":   descriptor.GetImportProgress(),
		"export_watched":    descriptor.GetExportWatched(),
		"export_unwatched":  descriptor.GetExportUnwatched(),
		"import_favorites":  descriptor.GetImportFavorites(),
		"export_favorites":  descriptor.GetExportFavorites(),
		"remove_favorites":  descriptor.GetRemoveFavorites(),
		"import_watchlist":  descriptor.GetImportWatchlist(),
		"export_watchlist":  descriptor.GetExportWatchlist(),
		"remove_watchlist":  descriptor.GetRemoveWatchlist(),
		"scrobble_playback": descriptor.GetScrobblePlayback(),
		"import_ratings":    descriptor.GetImportRatings(),
		"export_ratings":    descriptor.GetExportRatings(),
		"sync_dropped":      descriptor.GetSyncDropped(),
	}
	for flag, set := range flags {
		if !set {
			t.Errorf("%s is not advertised", flag)
		}
	}
	// Rating a title on Trakt does not mark it watched, so no rating waits
	// for a play.
	if gated := descriptor.GetRatingExportRequiresWatched(); len(gated) != 0 {
		t.Errorf("rating_export_requires_watched = %v, want none", gated)
	}
	if descriptor.GetProvidesWatchlistOrder() {
		t.Error("provides_watchlist_order is advertised; Trakt's watchlist order is not synced")
	}
	if !reflect.DeepEqual(descriptor.GetAuthMethods(), []pluginv1.WatchSyncAuthMethod{pluginv1.WatchSyncAuthMethod_WATCH_SYNC_AUTH_METHOD_DEVICE_CODE}) {
		t.Errorf("auth methods = %v, want device code", descriptor.GetAuthMethods())
	}
	wantMedia := []pluginv1.WatchSyncMediaType{
		pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_MOVIE,
		pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE,
		pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_SERIES,
	}
	if !reflect.DeepEqual(descriptor.GetSupportedMediaTypes(), wantMedia) {
		t.Errorf("media types = %v, want %v", descriptor.GetSupportedMediaTypes(), wantMedia)
	}
	if !reflect.DeepEqual(descriptor.GetExternalIdNamespaces(), []string{"imdb", "tmdb", "tvdb"}) {
		t.Errorf("namespaces = %v", descriptor.GetExternalIdNamespaces())
	}
	if descriptor.GetMaxBatchSize() != 100 {
		t.Errorf("max batch size = %d, want 100", descriptor.GetMaxBatchSize())
	}
}

// The app credentials are install-wide: the client ID is public and the
// secret is kept on the host's protected path.
func TestManifestDeclaresTheTraktAppConfig(t *testing.T) {
	t.Parallel()
	schemas := loadManifest(t).GetGlobalConfigSchema()
	if len(schemas) != 2 || schemas[0].GetKey() != "app" || !schemas[0].GetRequired() {
		t.Fatalf("global config = %v", schemas)
	}
	fields := map[string]*pluginv1.AdminFormField{}
	for _, field := range schemas[0].GetAdminForm().GetFields() {
		fields[field.GetKey()] = field
	}
	if id := fields["client_id"]; id == nil || id.GetSecret() || id.GetControl() == pluginv1.AdminFormControl_ADMIN_FORM_CONTROL_PASSWORD || !id.GetRequired() {
		t.Fatalf("client_id field = %v", id)
	}
	if secret := fields["client_secret"]; secret == nil || !secret.GetSecret() || secret.GetRequired() {
		t.Fatalf("client_secret field = %v", secret)
	}
	if len(fields) != 2 {
		t.Fatalf("fields = %v", fields)
	}
}

type diagnosticSettingRecorder struct {
	enabled bool
	calls   int
}

func (r *diagnosticSettingRecorder) SetPlaybackDiagnostics(enabled bool) {
	r.enabled = enabled
	r.calls++
}

func TestRuntimeConfigureDiagnostics(t *testing.T) {
	recorder := &diagnosticSettingRecorder{}
	rt := &pluginRuntime{manifest: loadManifest(t), provider: recorder}
	response, err := rt.GetManifest(context.Background(), &pluginv1.GetManifestRequest{})
	if err != nil || response.GetManifest() != rt.manifest {
		t.Fatalf("manifest = %v, %v", response, err)
	}
	entry := func(value any) *pluginv1.ConfigEntry {
		v, err := structpb.NewStruct(map[string]any{"playback": value})
		if err != nil {
			t.Fatal(err)
		}
		return &pluginv1.ConfigEntry{Key: "diagnostics", Value: v}
	}
	for _, tc := range []struct {
		name    string
		entries []*pluginv1.ConfigEntry
		enabled bool
		invalid bool
	}{
		{name: "absent defaults off"},
		{name: "enable", entries: []*pluginv1.ConfigEntry{entry(true)}, enabled: true},
		{name: "repeat enable", entries: []*pluginv1.ConfigEntry{entry(true)}, enabled: true},
		{name: "string rejected", entries: []*pluginv1.ConfigEntry{entry("true")}, enabled: true, invalid: true},
		{name: "null rejected", entries: []*pluginv1.ConfigEntry{entry(nil)}, enabled: true, invalid: true},
		{name: "duplicates rejected", entries: []*pluginv1.ConfigEntry{entry(false), entry(true)}, enabled: true, invalid: true},
		{name: "disable", entries: []*pluginv1.ConfigEntry{entry(false)}},
		{name: "enable again", entries: []*pluginv1.ConfigEntry{entry(true)}, enabled: true},
		{name: "empty object disables", entries: []*pluginv1.ConfigEntry{{Key: "diagnostics"}}},
		{name: "enable before removal", entries: []*pluginv1.ConfigEntry{entry(true)}, enabled: true},
		{name: "unrelated app entry resets omitted diagnostics", entries: []*pluginv1.ConfigEntry{{Key: "app"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := recorder.calls
			_, err := rt.Configure(context.Background(), &pluginv1.ConfigureRequest{Config: tc.entries})
			if tc.invalid {
				if status.Code(err) != codes.InvalidArgument || recorder.calls != before {
					t.Fatalf("invalid config changed state: %v", err)
				}
			} else if err != nil || recorder.calls != before+1 {
				t.Fatalf("configure: %v", err)
			}
			if recorder.enabled != tc.enabled {
				t.Fatalf("enabled = %v, want %v", recorder.enabled, tc.enabled)
			}
		})
	}
}

func TestManifestDiagnosticsSettingIsOptionalBoolean(t *testing.T) {
	setting := loadManifest(t).GetGlobalConfigSchema()[1]
	if setting.GetKey() != "diagnostics" || setting.GetRequired() {
		t.Fatalf("setting = %v", setting)
	}
	var schema struct {
		Properties map[string]struct {
			Type    string
			Default bool
		}
		AdditionalProperties bool
	}
	if err := json.Unmarshal([]byte(setting.GetJsonSchema()), &schema); err != nil {
		t.Fatal(err)
	}
	field, ok := schema.Properties["playback"]
	if !ok || field.Type != "boolean" || field.Default || schema.AdditionalProperties {
		t.Fatalf("schema = %s", setting.GetJsonSchema())
	}
	fields := setting.GetAdminForm().GetFields()
	if len(fields) != 1 || fields[0].GetKey() != "playback" || fields[0].GetControl() != pluginv1.AdminFormControl_ADMIN_FORM_CONTROL_SWITCH || fields[0].GetSecret() || fields[0].GetRequired() {
		t.Fatalf("fields = %v", fields)
	}
}
