package main

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/api"
)

// The book search tells the Add to library dialog which providers it skipped
// or lost by provider key, and the dialog turns each key into a name with
// providerDisplayName (#4212). A provider missing from PROVIDER_NAMES shows as
// its raw key ("ranobedb"). This builds every provider set the settings can
// select, with every optional source switched on, and checks each provider's
// key against web/src/util/metadataSource.ts, so registering a new provider
// without a display name fails here.
func TestEveryRegisteredProviderHasADisplayName(t *testing.T) {
	src, err := os.ReadFile("../../web/src/util/metadataSource.ts")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)const PROVIDER_NAMES[^{]*\{(.*?)\n\}`).FindSubmatch(src)
	if block == nil {
		t.Fatal("PROVIDER_NAMES not found in metadataSource.ts")
	}
	named := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\s*(\w+):\s*'`).FindAllSubmatch(block[1], -1) {
		named[string(m[1])] = true
	}

	ctx := context.Background()
	m, repo := metadataProvidersFixture(t)
	for key, value := range map[string]string{
		settingGoogleBooksAPIKey:        "gb-key",
		api.SettingHardcoverAPIToken:    "hc-token",
		api.SettingMetadataBookRanobeDB: "true",
	} {
		if err := repo.Set(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}

	seen := map[string]bool{}
	for _, primary := range api.MetadataPrimaryProviders {
		if err := repo.Set(ctx, api.SettingMetadataPrimaryProvider, primary); err != nil {
			t.Fatal(err)
		}
		set := m.build(ctx)
		if set.primaryName != primary {
			t.Fatalf("primary %q resolved to %q", primary, set.primaryName)
		}
		seen[strings.ToLower(set.primary.Name())] = true
		for _, p := range set.enrichers {
			seen[strings.ToLower(p.Name())] = true
		}
	}
	// A sanity floor, so a fixture that stops registering sources cannot
	// pass by checking nothing.
	for _, want := range []string{"openlibrary", "hardcover", "googlebooks", "dnb", "nb", "bnf", "bne", "ranobedb"} {
		if !seen[want] {
			t.Errorf("provider %q was not registered by any provider set", want)
		}
	}
	for key := range seen {
		if !named[key] {
			t.Errorf("provider %q has no entry in PROVIDER_NAMES in web/src/util/metadataSource.ts", key)
		}
	}
}
