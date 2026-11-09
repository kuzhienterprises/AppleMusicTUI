package apple

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Artist is the part of a catalogue artist the recommender needs: the id to ask
// for their songs, and the name to show.
type Artist struct {
	ID   string
	Name string
}

type artistResource struct {
	ID         string `json:"id"`
	Attributes *struct {
		Name string `json:"name"`
	} `json:"attributes"`
}

// SearchArtist finds the catalogue artist behind a name.
//
// An exact match wins over whatever the catalogue listed first, which matters
// for credits like "A.R. Rahman & Friends": searching the name has to land on
// the artist, not on an act that mentions them.
func (c *Client) SearchArtist(ctx context.Context, name string) (Artist, error) {
	query := url.Values{}
	query.Set("term", name)
	query.Set("types", "artists")
	query.Set("limit", "5")

	var resp struct {
		Results struct {
			Artists struct {
				Data []artistResource `json:"data"`
			} `json:"artists"`
		} `json:"results"`
	}
	if err := c.do(ctx, fmt.Sprintf("/v1/catalog/%s/search", c.Storefront), query, &resp); err != nil {
		return Artist{}, err
	}

	artists := make([]Artist, 0, len(resp.Results.Artists.Data))
	for _, item := range resp.Results.Artists.Data {
		if item.Attributes == nil || item.ID == "" || item.Attributes.Name == "" {
			continue
		}
		artists = append(artists, Artist{ID: item.ID, Name: item.Attributes.Name})
	}
	if len(artists) == 0 {
		return Artist{}, fmt.Errorf("no catalogue artist matches %q", name)
	}

	want := normaliseName(name)
	for _, artist := range artists {
		if normaliseName(artist.Name) == want {
			return artist, nil
		}
	}
	for _, artist := range artists {
		got := normaliseName(artist.Name)
		if want != "" && got != "" && (strings.Contains(got, want) || strings.Contains(want, got)) {
			return artist, nil
		}
	}
	return artists[0], nil
}

// ArtistSongs returns an artist's catalogue songs in the order the catalogue
// ranks them: the recordings their listeners actually play, most played first.
// That ordering is the point: it is a popularity signal for one artist, which
// is what keeps a recommendation from being an obscure B-side.
func (c *Client) ArtistSongs(ctx context.Context, id string, limit int) ([]Song, error) {
	if limit <= 0 {
		limit = 20
	}
	query := url.Values{"limit": {strconv.Itoa(limit)}}

	var resp struct {
		Data []songResource `json:"data"`
	}
	if err := c.do(ctx, fmt.Sprintf("/v1/catalog/%s/artists/%s/songs", c.Storefront, id), query, &resp); err != nil {
		return nil, err
	}
	return mapSongs(resp.Data), nil
}

// ChartSongs returns the storefront's most played songs. It is the closest
// thing this app has to a crowd: not what one listener likes, but what everyone
// in the same storefront is playing. The recommender uses it as the minority of
// the pool, never as the spine of it.
func (c *Client) ChartSongs(ctx context.Context, limit int) ([]Song, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	query := url.Values{}
	query.Set("types", "songs")
	query.Set("limit", strconv.Itoa(limit))

	var resp struct {
		Results struct {
			Songs []struct {
				Data []songResource `json:"data"`
			} `json:"songs"`
		} `json:"results"`
	}
	if err := c.do(ctx, fmt.Sprintf("/v1/catalog/%s/charts", c.Storefront), query, &resp); err != nil {
		return nil, err
	}
	if len(resp.Results.Songs) == 0 {
		return nil, fmt.Errorf("the storefront has no song chart")
	}
	// The first chart is the overall one; the rest are per genre.
	return mapSongs(resp.Results.Songs[0].Data), nil
}

// normaliseName keeps the letters and digits of a name, so "A.R. Rahman" and
// "AR Rahman" compare equal.
func normaliseName(text string) string {
	var builder strings.Builder
	for _, char := range strings.ToLower(text) {
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' {
			builder.WriteRune(char)
		}
	}
	return builder.String()
}
