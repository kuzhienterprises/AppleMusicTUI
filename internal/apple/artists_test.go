package apple

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// songJSON is the part of a song resource these tests need.
func songJSON(id, name, artist, genre string) map[string]any {
	return map[string]any{
		"id":   id,
		"type": "songs",
		"attributes": map[string]any{
			"name":             name,
			"artistName":       artist,
			"albumName":        "Album",
			"durationInMillis": 1000,
			"genreNames":       []string{genre},
			"previews":         []map[string]any{{"url": "https://example.test/" + id + ".m4a"}},
		},
	}
}

// Searching a name must land on the artist, not on whatever mentioned them
// first: catalogue search happily returns tribute acts.
func TestSearchArtistPrefersTheExactName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/catalog/in/search" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("types"); got != "artists" {
			t.Errorf("types = %q, want artists", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": map[string]any{
				"artists": map[string]any{
					"data": []map[string]any{
						{"id": "1", "attributes": map[string]any{"name": "A.R. Rahman Tribute Band"}},
						{"id": "2", "attributes": map[string]any{"name": "A.R. Rahman"}},
					},
				},
			},
		})
	}))
	defer server.Close()

	client := NewClient("token", "user", "in")
	client.BaseURL = server.URL

	artist, err := client.SearchArtist(context.Background(), "A.R. Rahman")
	if err != nil {
		t.Fatalf("SearchArtist: %v", err)
	}
	if artist.ID != "2" || artist.Name != "A.R. Rahman" {
		t.Errorf("artist = %+v, want the exact match", artist)
	}
}

func TestSearchArtistWithoutAMatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": map[string]any{"artists": map[string]any{"data": []map[string]any{}}},
		})
	}))
	defer server.Close()

	client := NewClient("token", "user", "in")
	client.BaseURL = server.URL

	if _, err := client.SearchArtist(context.Background(), "Nobody At All"); err == nil {
		t.Fatal("an empty result was accepted")
	}
}

func TestArtistSongsReadsThePopularOnes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/catalog/in/artists/42/songs" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("limit"); got != "5" {
			t.Errorf("limit = %q, want 5", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				songJSON("1", "Hukum", "Anirudh", "Tamil"),
				songJSON("2", "Ordinary Person", "Anirudh", "Tamil"),
			},
		})
	}))
	defer server.Close()

	client := NewClient("token", "user", "in")
	client.BaseURL = server.URL

	songs, err := client.ArtistSongs(context.Background(), "42", 5)
	if err != nil {
		t.Fatalf("ArtistSongs: %v", err)
	}
	if len(songs) != 2 || songs[0].Name != "Hukum" || songs[0].Genres[0] != "Tamil" {
		t.Errorf("songs = %+v", songs)
	}
	if !songs[0].Playable() {
		t.Error("the preview did not survive the mapping")
	}
}

// The charts response is a list of charts, the overall one first. Taking the
// wrong element would recommend by genre without anyone asking.
func TestChartSongsTakesTheOverallChart(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/catalog/in/charts" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("types"); got != "songs" {
			t.Errorf("types = %q, want songs", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": map[string]any{
				"songs": []map[string]any{
					{"data": []map[string]any{songJSON("1", "Overall", "A", "Pop")}},
					{"data": []map[string]any{songJSON("2", "Genre Only", "B", "Tamil")}},
				},
			},
		})
	}))
	defer server.Close()

	client := NewClient("token", "user", "in")
	client.BaseURL = server.URL

	songs, err := client.ChartSongs(context.Background(), 10)
	if err != nil {
		t.Fatalf("ChartSongs: %v", err)
	}
	if len(songs) != 1 || songs[0].Name != "Overall" {
		t.Errorf("songs = %+v, want the overall chart", songs)
	}
}

func TestSongKeyPrefersTheCatalogueID(t *testing.T) {
	if got := (Song{ID: "library", CatalogID: "catalogue"}).Key(); got != "catalogue" {
		t.Errorf("Key = %q, want the catalogue id", got)
	}
	if got := (Song{ID: "library"}).Key(); got != "library" {
		t.Errorf("Key = %q, want the library id", got)
	}
}
