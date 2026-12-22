package main

import (
	"github.com/vavallee/bindery/internal/api"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/mediaserver"
)

// wireMediaServers connects the importer to the Jellyfin, Emby and Plex
// refresher (#4475) and returns the settings handler for the same server list.
// The list is read live on every import, so Settings changes apply without a
// restart. A refresh still waiting out its debounce window when the process
// exits is dropped: it is a best effort nudge, and the media server's own
// scheduled scan still finds the book.
func wireMediaServers(sc *importer.Scanner, settings *db.SettingsRepo) *api.MediaServersHandler {
	store := mediaserver.NewStore(settings)
	sc.WithMediaServers(mediaserver.NewRefresher(store.Load, mediaserver.NewClient(), mediaserver.DefaultWindow))
	return api.NewMediaServersHandler(store)
}
