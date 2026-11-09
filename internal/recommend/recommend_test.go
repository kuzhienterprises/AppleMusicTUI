package recommend

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kuzhienterprises/AppleMusicTUI/internal/apple"
)

// song builds a playable catalogue track: a candidate without a preview cannot
// be queued, so the fixtures carry one.
func song(id, name, artist string, genres ...string) apple.Song {
	return apple.Song{
		ID:         id,
		CatalogID:  id,
		Name:       name,
		Artist:     artist,
		Genres:     genres,
		PreviewURL: "https://example.test/" + id + ".m4a",
	}
}

func TestBuildProfileTalliesTheHistory(t *testing.T) {
	plays := []apple.Song{
		song("1", "One", "Alpha & Guest", "Pop", "Dance"),
		song("2", "Two", "Alpha", "Pop"),
		song("3", "Three", "Beta", "Indie"),
		song("1", "One", "Alpha & Guest", "Pop", "Dance"),
	}

	profile := BuildProfile(plays, []string{"Late Night"})

	// The repeat is dropped from the prompt but not from the tallies.
	if len(profile.Recent) != 3 || profile.Recent[0].Name != "One" {
		t.Errorf("the recent list lost its order: %+v", profile.Recent)
	}
	if len(profile.Artists) != 2 || profile.Artists[0].Name != "Alpha" || profile.Artists[0].Times != 3 {
		t.Errorf("artists = %+v, want Alpha three times first", profile.Artists)
	}
	if len(profile.Genres) != 3 || profile.Genres[0].Name != "Pop" || profile.Genres[0].Times != 3 {
		t.Errorf("genres = %+v, want Pop three times first", profile.Genres)
	}
	if len(profile.Playlists) != 1 || profile.Playlists[0] != "Late Night" {
		t.Errorf("playlists = %+v", profile.Playlists)
	}
}

// Lanes are the scenes the recommender balances around, so they have to come
// out of the history with their players attached.
func TestBuildProfileGroupsThePlaysIntoScenes(t *testing.T) {
	profile := BuildProfile([]apple.Song{
		song("1", "Hukum", "Anirudh", "Tamil", "Music", "Indian", "Regional Indian", "Soundtrack"),
		song("2", "Vaseegara", "Bombay Jayashri", "Tamil", "Music", "Indian"),
		song("3", "Hukum", "Anirudh", "Tamil", "Music", "Indian"),
		song("4", "Perfect", "Ed Sheeran", "Pop", "Music", "Singer/Songwriter"),
	}, nil)

	if len(profile.Lanes) != 2 {
		t.Fatalf("lanes = %+v, want Tamil and Pop", profile.Lanes)
	}
	if profile.Lanes[0].Name != "Tamil" || profile.Lanes[0].Plays != 3 {
		t.Errorf("the first lane is %+v, want Tamil three plays", profile.Lanes[0])
	}
	if profile.Lanes[0].Artists[0].Name != "Anirudh" || profile.Lanes[0].Artists[0].Times != 2 {
		t.Errorf("the Tamil artists are %+v", profile.Lanes[0].Artists)
	}
	if profile.Lanes[1].Name != "Pop" || profile.Lanes[1].Plays != 1 {
		t.Errorf("the second lane is %+v, want Pop", profile.Lanes[1])
	}
}

// "Music" is Apple's catch-all genre and matches everything, so it says
// nothing and is left out of the tally.
func TestBuildProfileIgnoresTheCatchAllGenre(t *testing.T) {
	profile := BuildProfile([]apple.Song{
		song("1", "One", "X", "Music", "Pop"),
	}, nil)

	if len(profile.Genres) != 1 || profile.Genres[0].Name != "Pop" {
		t.Errorf("genres = %+v, want only Pop", profile.Genres)
	}
}

// Taking the eight most played artists is how a queue fills with the same
// scene: the tally is one column and the scene somebody plays most owns it.
func TestSeedsSpreadAcrossTheScenes(t *testing.T) {
	profile := Profile{Lanes: []Lane{
		{Name: "Tamil", Plays: 30, Artists: []Count{{"Rahman", 10}, {"Anirudh", 8}, {"Harris", 5}}},
		{Name: "Pop", Plays: 4, Artists: []Count{{"Adele", 3}, {"Sheeran", 1}}},
	}}

	seeds := profile.Seeds(4)
	want := []Seed{
		{Artist: "Rahman", Lane: "Tamil"},
		{Artist: "Adele", Lane: "Pop"},
		{Artist: "Anirudh", Lane: "Tamil"},
		{Artist: "Sheeran", Lane: "Pop"},
	}
	if len(seeds) != len(want) {
		t.Fatalf("seeds = %+v, want %+v", seeds, want)
	}
	for i := range want {
		if seeds[i] != want[i] {
			t.Fatalf("seeds = %+v, want %+v", seeds, want)
		}
	}
}

// fakeCatalogue is a catalogue that knows a handful of artists and one chart.
type fakeCatalogue struct {
	artists map[string]apple.Artist
	songs   map[string][]apple.Song
	chart   []apple.Song
	err     error
	seeds   *[]string
}

func (f fakeCatalogue) SearchArtist(_ context.Context, name string) (apple.Artist, error) {
	if f.err != nil {
		return apple.Artist{}, f.err
	}
	if f.seeds != nil {
		*f.seeds = append(*f.seeds, name)
	}
	artist, ok := f.artists[name]
	if !ok {
		return apple.Artist{}, errors.New("no such artist")
	}
	return artist, nil
}

func (f fakeCatalogue) ArtistSongs(_ context.Context, id string, limit int) ([]apple.Song, error) {
	songs := f.songs[id]
	if len(songs) > limit {
		songs = songs[:limit]
	}
	return songs, nil
}

func (f fakeCatalogue) ChartSongs(_ context.Context, limit int) ([]apple.Song, error) {
	chart := f.chart
	if len(chart) > limit {
		chart = chart[:limit]
	}
	return chart, nil
}

// twoScenes is a listener who plays Tamil film music and a little pop, with a
// catalogue that has plenty of both.
func twoScenes() (Profile, fakeCatalogue) {
	profile := Profile{
		Lanes: []Lane{
			{Name: "Tamil", Plays: 30, Artists: []Count{{"Rahman", 10}}},
			{Name: "Pop", Plays: 6, Artists: []Count{{"Adele", 3}}},
		},
	}

	var tamil, pop []apple.Song
	for i := 0; i < 12; i++ {
		number := string(rune('A' + i))
		tamil = append(tamil, song("t"+number, "Tamil Track "+number, "Rahman", "Tamil", "Music"))
		pop = append(pop, song("p"+number, "Pop Track "+number, "Adele", "Pop", "Music"))
	}
	// The chart leans the way charts in this storefront do: mostly Tamil.
	chart := append([]apple.Song(nil), tamil[:8]...)
	chart = append(chart, pop[:2]...)

	catalogue := fakeCatalogue{
		artists: map[string]apple.Artist{
			"Rahman": {ID: "ar", Name: "Rahman"},
			"Adele":  {ID: "ad", Name: "Adele"},
		},
		songs: map[string][]apple.Song{"ar": tamil, "ad": pop},
		chart: chart,
	}
	return profile, catalogue
}

// The shortlist is what the model sees, so the balance has to happen before the
// prompt rather than after it: a pool that is 90% one scene produces a batch
// that is 90% one scene, whatever the instructions say.
func TestGatherBalancesTheShortlistAcrossScenes(t *testing.T) {
	profile, catalogue := twoScenes()

	pool, err := Gather(context.Background(), catalogue, profile, Retrieval{
		Seeds: 2, PerArtist: 12, Chart: 10, Pool: 10,
	})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if len(pool) != 10 {
		t.Fatalf("pool has %d tracks, want 10", len(pool))
	}

	counts := map[string]int{}
	for _, candidate := range pool {
		counts[candidate.Lane]++
	}
	if counts["Tamil"] != 5 || counts["Pop"] != 5 {
		t.Errorf("pool = %v, want five from each scene", counts)
	}
}

// Songs already in the history, songs already queued, covers and duplicate
// releases are not recommendations: they are the same track offered twice.
func TestGatherSkipsWhatWasAlreadyPlayed(t *testing.T) {
	profile, catalogue := twoScenes()
	profile.Recent = []apple.Song{
		song("tA", "Tamil Track A", "Rahman", "Tamil"),
		// A re-release: the same song under another id.
		song("rel", "Tamil Track B", "Rahman", "Tamil"),
	}
	profile.Queued = []string{"Queued Song — Rahman"}

	catalogue.songs["ar"] = append([]apple.Song{
		song("tq", "Queued Song", "Rahman", "Tamil"),
		song("tcov", "Hallelujah (Cover Version)", "Rahman", "Tamil"),
		song("tkar", "Karaoke Night", "Rahman", "Tamil"),
	}, catalogue.songs["ar"]...)

	pool, err := Gather(context.Background(), catalogue, profile, Retrieval{
		Seeds: 1, PerArtist: 12, Chart: 0, Pool: 20,
	})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	unwanted := map[string]string{
		"Tamil Track A":     "played recently",
		"Tamil Track B":     "a re-release of something played recently",
		"Queued Song":       "already queued",
		"Hallelujah (Cover": "a cover",
		"Karaoke Night":     "a karaoke backing",
	}
	for _, candidate := range pool {
		if why, bad := unwanted[candidate.Song.Name]; bad {
			t.Errorf("%q is in the pool: %s", candidate.Song.Name, why)
		}
	}
}

// One artist with an awkward credit should cost that artist, not the whole
// recommendation.
func TestGatherSurvivesASeedThatCannotBeFound(t *testing.T) {
	profile, catalogue := twoScenes()

	pool, err := Gather(context.Background(), catalogue, profile, Retrieval{Seeds: 2, Pool: 5})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if len(pool) == 0 {
		t.Fatal("one dead seed emptied the pool")
	}
}

// fakeModel answers with whatever the test wants, which is how the ranking and
// the tidying up around it are checked without a network.
type fakeModel struct {
	answer string
	err    error
	called bool
	system string
	user   string
}

func (f *fakeModel) JSON(_ context.Context, _ string, _ map[string]any, system, user string) ([]byte, error) {
	f.called = true
	f.system, f.user = system, user
	return []byte(f.answer), f.err
}

// alternating is a shortlist that alternates scenes, the way Gather hands one
// over. Each track has its own artist, so the per-artist cap does not decide
// what these tests are about.
func alternating() []Candidate {
	var candidates []Candidate
	for i := 0; i < 6; i++ {
		letter := string(rune('A' + i))
		candidates = append(candidates,
			Candidate{
				Song:   song("t"+letter, "Tamil "+letter, "Tamil Artist "+letter, "Tamil"),
				Lane:   "Tamil",
				Source: SourceArtist,
			},
			Candidate{
				Song:   song("p"+letter, "Pop "+letter, "Pop Artist "+letter, "Pop"),
				Lane:   "Pop",
				Source: SourceArtist,
			},
		)
	}
	return candidates
}

func TestChooseTakesTheModelsPicksInOrder(t *testing.T) {
	model := &fakeModel{answer: `{"picks":[
		{"index": 3, "why": " the Tamil you keep coming back to "},
		{"index": 2, "why": "a pop song for the drive"}
	]}`}

	picks, err := Choose(context.Background(), model, Profile{}, alternating(), Choice{Count: 2})
	if err != nil {
		t.Fatalf("Choose: %v", err)
	}
	if !model.called {
		t.Fatal("the model was never asked")
	}
	if len(picks) != 2 {
		t.Fatalf("got %d picks, want 2", len(picks))
	}
	if picks[0].Song.Name != "Tamil B" || picks[0].Why != "the Tamil you keep coming back to" {
		t.Errorf("the first pick is %+v, want the model's third entry", picks[0])
	}
	if picks[1].Song.Name != "Pop A" {
		t.Errorf("the second pick is %+v, want the model's second entry", picks[1])
	}
}

// The model is good at taste and unreliable at arithmetic: a batch that is
// three quarters one scene gets trimmed, and the rest is filled from the
// shortlist rather than left short.
func TestChooseEnforcesTheSceneCapAndFills(t *testing.T) {
	model := &fakeModel{answer: `{"picks":[
		{"index": 1, "why": "one"},
		{"index": 3, "why": "two"},
		{"index": 5, "why": "three"},
		{"index": 7, "why": "four"},
		{"index": 9, "why": "five"}
	]}`}

	picks, err := Choose(context.Background(), model, Profile{}, alternating(), Choice{Count: 4, PerLane: 2})
	if err != nil {
		t.Fatalf("Choose: %v", err)
	}
	if len(picks) != 4 {
		t.Fatalf("got %d picks, want 4", len(picks))
	}
	lanes := map[string]int{}
	for _, pick := range picks {
		for _, candidate := range alternating() {
			if candidate.Song.ID == pick.Song.ID {
				lanes[candidate.Lane]++
			}
		}
	}
	if lanes["Tamil"] != 2 || lanes["Pop"] != 2 {
		t.Errorf("picks = %v, want two from each scene", lanes)
	}
}

// A model that answers with nonsense, an index out of range or an artist it has
// already used should still produce a full batch: the shortlist is playable on
// its own.
func TestChooseFillsAroundABadAnswer(t *testing.T) {
	model := &fakeModel{answer: `{"picks":[
		{"index": 0, "why": "not a number"},
		{"index": 99, "why": "past the end"},
		{"index": 1, "why": "one"}
	]}`}

	picks, err := Choose(context.Background(), model, Profile{}, alternating(), Choice{Count: 5})
	if err != nil {
		t.Fatalf("Choose: %v", err)
	}
	if len(picks) != 5 {
		t.Fatalf("got %d picks, want a full batch of 5", len(picks))
	}
	if picks[0].Why != "one" {
		t.Errorf("the model's reason was lost: %+v", picks[0])
	}
	if picks[1].Why == "" {
		t.Error("a filled pick has no reason at all")
	}
}

func TestChooseReportsTheModelsFailure(t *testing.T) {
	model := &fakeModel{err: errors.New("no key")}

	if _, err := Choose(context.Background(), model, Profile{}, alternating(), Choice{Count: 5}); err == nil {
		t.Fatal("the model's error was swallowed")
	}
}

// The prompt is the product of this package, so it is checked the way a layout
// would be: the things the model needs to know have to be in it.
func TestPromptCarriesTheHistoryAndTheShortlist(t *testing.T) {
	profile := BuildProfile([]apple.Song{
		song("1", "Karma Police", "Radiohead", "Alternative"),
		song("2", "Sweater Weather", "The Neighbourhood", "Alternative"),
	}, []string{"Gym", "Late Night"})

	system, user := rankPrompt(profile, []Candidate{
		{Song: song("3", "Hukum", "Anirudh", "Tamil"), Lane: "Tamil", Source: SourceArtist},
	}, Choice{Count: 3, PerArtist: 1, PerLane: 2}.withDefaults())

	if !strings.Contains(user, "Karma Police | Radiohead") {
		t.Errorf("the recent plays are missing:\n%s", user)
	}
	if !strings.Contains(user, "- Alternative (2 plays)") {
		t.Errorf("the scenes are missing:\n%s", user)
	}
	if !strings.Contains(user, "1. Tamil | Hukum - Anirudh") {
		t.Errorf("the shortlist is missing or is not numbered:\n%s", user)
	}
	if !strings.Contains(user, "- Gym") || !strings.Contains(user, "- Late Night") {
		t.Errorf("the playlists are missing:\n%s", user)
	}
	if !strings.Contains(user, "Pick 3 by number.") {
		t.Errorf("the count is missing:\n%s", user)
	}
	if !strings.Contains(system, "never name a track yourself") {
		t.Errorf("the system prompt does not close the shortlist:\n%s", system)
	}
}

func TestFirstArtist(t *testing.T) {
	cases := map[string]string{
		"Radiohead":                           "Radiohead",
		"Lady Gaga & Bruno Mars":              "Lady Gaga",
		"Deepthi Suresh, Anirudh Ravichander": "Deepthi Suresh",
		"Calvin Harris feat. Dua Lipa":        "Calvin Harris",
		"Simon & Garfunkel":                   "Simon",
		"Earth, Wind & Fire":                  "Earth",
		"":                                    "",
	}
	for credit, want := range cases {
		if got := firstArtist(credit); got != want {
			t.Errorf("firstArtist(%q) = %q, want %q", credit, got, want)
		}
	}
}

func TestNormaliseIgnoresCaseAndPunctuation(t *testing.T) {
	if got, want := normalise("Don't Stop Me Now"), normalise("Dont Stop Me Now"); got != want {
		t.Errorf("normalise = %q, want %q", got, want)
	}
}
