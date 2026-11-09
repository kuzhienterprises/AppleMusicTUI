// Package recommend builds a queue out of a listening history.
//
// The shape follows the one the big services use, scaled down to one listener:
// retrieve real recordings from the catalogue, rank them, then re-rank for
// variety. Retrieval is the part that matters most. An earlier version asked
// the model to name tracks from memory, which produced covers, obscure B-sides
// and a queue that leaned on the one scene the listener played most.
//
// Now the model only ever chooses from a shortlist the catalogue supplied, by
// number, so a track it imagines cannot reach the queue and a scene it favours
// cannot fill it: the shortlist is balanced across scenes before the model sees
// it, and the batch is capped per artist and per scene after.
package recommend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/kuzhienterprises/AppleMusicTUI/internal/apple"
)

// Count is one entry in a tally, used for the artists, genres and scenes the
// prompt carries.
type Count struct {
	Name  string
	Times int
}

// Lane is a scene the listener spends time in: a language for film music
// ("Tamil", "Bollywood"), a genre otherwise ("Pop", "Hip-Hop").
//
// Lanes are what keep a queue from turning into one language. Apple's genre
// names say "Tamil" on a Tamil film song and "Pop" on a Western one, so the
// first real genre is a good enough label for the scene a track belongs to.
type Lane struct {
	Name    string
	Plays   int
	Artists []Count
}

// Profile is what the listener's own history says about them. It is a summary
// rather than the history itself: names and tallies say more per token than a
// hundred rows of timestamps.
type Profile struct {
	Recent    []apple.Song
	Artists   []Count
	Genres    []Count
	Lanes     []Lane
	Playlists []string
	// Queued is what the player already has lined up. It matters when the
	// queue is being extended rather than filled: nothing must come back that
	// is about to play anyway.
	Queued []string
}

// BuildProfile tallies the history. The recent list keeps its order, because
// newest-first is the strongest signal in it: what somebody played an hour ago
// says more than what they played last month.
//
// The list is deduplicated for the prompt while the tallies are not: a track
// played three times in the window is three data points about the artist, but
// three identical lines would only spend tokens saying it once.
func BuildProfile(plays []apple.Song, playlists []string) Profile {
	profile := Profile{Playlists: playlists}

	recent := make([]apple.Song, 0, len(plays))
	seen := map[string]bool{}
	artists := map[string]int{}
	genres := map[string]int{}
	lanePlays := map[string]int{}
	laneArtists := map[string]map[string]int{}

	for _, song := range plays {
		artist := firstArtist(song.Artist)
		if artist != "" {
			artists[artist]++
		}
		for _, genre := range song.Genres {
			// "Music" is Apple's catch-all rather than a genre, and it
			// matches everything.
			if isNoiseGenre(genre) {
				continue
			}
			genres[genre]++
		}
		if lane := laneOf(song); lane != "" {
			lanePlays[lane]++
			if laneArtists[lane] == nil {
				laneArtists[lane] = map[string]int{}
			}
			if artist != "" {
				laneArtists[lane][artist]++
			}
		}

		key := normalise(song.Name) + "\x00" + normalise(song.Artist)
		if seen[key] {
			continue
		}
		seen[key] = true
		recent = append(recent, song)
	}

	profile.Recent = recent
	profile.Artists = tally(artists)
	profile.Genres = tally(genres)

	for name, plays := range lanePlays {
		profile.Lanes = append(profile.Lanes, Lane{
			Name:    name,
			Plays:   plays,
			Artists: tally(laneArtists[name]),
		})
	}
	sort.Slice(profile.Lanes, func(i, j int) bool {
		if profile.Lanes[i].Plays != profile.Lanes[j].Plays {
			return profile.Lanes[i].Plays > profile.Lanes[j].Plays
		}
		return profile.Lanes[i].Name < profile.Lanes[j].Name
	})

	return profile
}

// tally sorts a count map into the order the prompt wants it: most played
// first, ties broken by name so the same history always builds the same prompt.
func tally(counts map[string]int) []Count {
	tallied := make([]Count, 0, len(counts))
	for name, times := range counts {
		tallied = append(tallied, Count{Name: name, Times: times})
	}
	sort.Slice(tallied, func(i, j int) bool {
		if tallied[i].Times != tallied[j].Times {
			return tallied[i].Times > tallied[j].Times
		}
		return tallied[i].Name < tallied[j].Name
	})
	return tallied
}

// noiseGenres are the labels every track carries: Apple's catch-all "Music", and
// the placement labels ("Indian", "Soundtrack") that say nothing about the scene
// a track belongs to.
var noiseGenres = map[string]bool{
	"music":                              true,
	"indian":                             true,
	"world":                              true,
	"soundtrack":                         true,
	"regional indian":                    true,
	"original motion picture soundtrack": true,
}

func isNoiseGenre(genre string) bool {
	genre = strings.TrimSpace(genre)
	return genre == "" || noiseGenres[strings.ToLower(genre)]
}

// laneOf is the scene a track belongs to: the first genre that is not a
// placement label.
func laneOf(song apple.Song) string {
	for _, genre := range song.Genres {
		if isNoiseGenre(genre) {
			continue
		}
		return strings.TrimSpace(genre)
	}
	return ""
}

// Seed is an artist the pool is built around, and the scene they were picked
// from.
type Seed struct {
	Artist string
	Lane   string
}

// Seeds picks the artists to build the pool around, one lane at a time.
//
// Taking the eight most played artists is how a queue ends up as the same four
// singers: the tally is a single column and the top scene owns it. This walks
// the lanes instead, taking one artist from each in the first pass and a second
// from each in the next, so a scene listened to ten times as much still only
// gets one extra seed per pass.
func (p Profile) Seeds(limit int) []Seed {
	if limit <= 0 {
		limit = 8
	}

	seeds := make([]Seed, 0, limit)
	seen := map[string]bool{}
	for round := 0; len(seeds) < limit; round++ {
		added := false
		for _, lane := range p.Lanes {
			if len(seeds) >= limit {
				break
			}
			if round >= len(lane.Artists) {
				continue
			}
			artist := lane.Artists[round].Name
			if seen[artist] {
				continue
			}
			seen[artist] = true
			seeds = append(seeds, Seed{Artist: artist, Lane: lane.Name})
			added = true
		}
		if !added {
			break
		}
	}
	return seeds
}

// excluded is the set of tracks the pool must not offer: what is already in the
// history, and what is already queued. Both ids and title-and-artist are kept,
// because a re-release has a different id for the same song. The queue arrives
// as rendered labels, so those are matched as labels rather than as id keys.
func (p Profile) excluded() map[string]bool {
	excluded := make(map[string]bool, len(p.Recent)+len(p.Queued))
	for _, song := range p.Recent {
		excluded["id:"+song.Key()] = true
		excluded["track:"+trackKey(song.Name, song.Artist)] = true
	}
	for _, label := range p.Queued {
		excluded["label:"+normalise(label)] = true
	}
	return excluded
}

// trackKey is the identity of a recording across releases: the title and the
// primary artist, lowercased and stripped of punctuation.
func trackKey(title, artist string) string {
	key := normalise(title)
	if primary := normalise(firstArtist(artist)); primary != "" {
		key += "\x00" + primary
	}
	return key
}

// LanguageModel is the part of the OpenAI client the recommender uses. It is an
// interface so the tests can answer without a network, and so a different
// provider could be dropped in without touching the prompt.
type LanguageModel interface {
	JSON(ctx context.Context, name string, schema map[string]any, system, user string) ([]byte, error)
}

// Catalogue is the part of the Apple client retrieval needs. It is an interface
// so the pool can be tested without Apple, and so the recommender does not care
// how the catalogue is reached.
type Catalogue interface {
	SearchArtist(ctx context.Context, name string) (apple.Artist, error)
	ArtistSongs(ctx context.Context, id string, limit int) ([]apple.Song, error)
	ChartSongs(ctx context.Context, limit int) ([]apple.Song, error)
}

// Where a candidate came from. The distinction is kept because the two are not
// equally personal: an artist pick is something the listener already likes,
// while a chart pick is a guess about the crowd.
const (
	SourceArtist = "artist"
	SourceCharts = "charts"
)

// Candidate is one real recording the catalogue offered, with the scene it
// belongs to and where it came from.
type Candidate struct {
	Song   apple.Song
	Lane   string
	Source string
}

// Retrieval sizes the pool. The defaults are deliberately modest: eight seeds
// is eight artist lookups and eight song lookups, and sixty candidates is a
// shortlist the model can actually weigh.
type Retrieval struct {
	Seeds     int
	PerArtist int
	Chart     int
	Pool      int
}

func (r Retrieval) withDefaults() Retrieval {
	if r.Seeds <= 0 {
		r.Seeds = 8
	}
	if r.PerArtist <= 0 {
		r.PerArtist = 10
	}
	if r.Chart <= 0 {
		r.Chart = 50
	}
	if r.Pool <= 0 {
		r.Pool = 60
	}
	return r
}

// Gather builds the shortlist: the popular songs of the artists the listener
// plays, plus the storefront chart, balanced across scenes.
//
// A seed that cannot be looked up is skipped rather than fatal. One artist with
// an awkward credit is not a reason to refuse to recommend anything.
func Gather(ctx context.Context, catalogue Catalogue, profile Profile, retrieval Retrieval) ([]Candidate, error) {
	retrieval = retrieval.withDefaults()
	excluded := profile.excluded()

	var (
		pool     []Candidate
		firstErr error
		seenID   = map[string]bool{}
		seenSong = map[string]bool{}
	)

	add := func(song apple.Song, lane, source string) {
		// Only playable recordings are useful here: a candidate without a
		// preview cannot be queued.
		if song.Name == "" || !song.Playable() || looksLikeCover(song) {
			return
		}
		id := song.Key()
		key := trackKey(song.Name, song.Artist)
		label := "label:" + normalise(song.Name+" "+song.Artist)
		if id == "" || seenID[id] || seenSong[key] ||
			excluded["id:"+id] || excluded["track:"+key] || excluded[label] {
			return
		}
		if lane == "" {
			lane = "Other"
		}
		seenID[id] = true
		seenSong[key] = true
		pool = append(pool, Candidate{Song: song, Lane: lane, Source: source})
	}

	for _, seed := range profile.Seeds(retrieval.Seeds) {
		artist, err := catalogue.SearchArtist(ctx, seed.Artist)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		songs, err := catalogue.ArtistSongs(ctx, artist.ID, retrieval.PerArtist)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, song := range songs {
			lane := laneOf(song)
			if lane == "" {
				lane = seed.Lane
			}
			add(song, lane, SourceArtist)
		}
	}

	if chart, err := catalogue.ChartSongs(ctx, retrieval.Chart); err == nil {
		for _, song := range chart {
			add(song, laneOf(song), SourceCharts)
		}
	} else if firstErr == nil {
		firstErr = err
	}

	if len(pool) == 0 {
		if firstErr != nil {
			return nil, fmt.Errorf("building the pool: %w", firstErr)
		}
		return nil, errors.New("the catalogue offered nothing left to play")
	}
	return balance(pool, retrieval.Pool, profile), nil
}

// balance takes from the scenes in turn rather than from the pool in order.
// Without this the pool is whatever the loudest scene produced, and the model,
// being agreeable, would fill the queue with it.
func balance(pool []Candidate, size int, profile Profile) []Candidate {
	if len(pool) <= size {
		return pool
	}

	byLane := map[string][]Candidate{}
	for _, candidate := range pool {
		byLane[candidate.Lane] = append(byLane[candidate.Lane], candidate)
	}

	order := laneOrder(profile, byLane)
	balanced := make([]Candidate, 0, size)
	for len(balanced) < size {
		added := false
		for _, lane := range order {
			if len(balanced) == size {
				break
			}
			if len(byLane[lane]) == 0 {
				continue
			}
			balanced = append(balanced, byLane[lane][0])
			byLane[lane] = byLane[lane][1:]
			added = true
		}
		if !added {
			break
		}
	}
	return balanced
}

// laneOrder is the listener's own lanes first, most played first, then anything
// else the catalogue offered, so an unexpected scene joins the back of the
// queue rather than the front.
func laneOrder(profile Profile, byLane map[string][]Candidate) []string {
	order := make([]string, 0, len(byLane))
	seen := map[string]bool{}
	for _, lane := range profile.Lanes {
		if _, ok := byLane[lane.Name]; ok && !seen[lane.Name] {
			order = append(order, lane.Name)
			seen[lane.Name] = true
		}
	}
	rest := make([]string, 0, len(byLane))
	for lane := range byLane {
		if !seen[lane] {
			rest = append(rest, lane)
		}
	}
	sort.Strings(rest)
	return append(order, rest...)
}

// coverWords are the labels of the recordings that are not the one meant: a
// karaoke backing, a tribute act, a re-recording by the same artist's session
// band.
var coverWords = []string{
	"cover version", "karaoke", "tribute", "in the style of",
	"made famous", "originally performed", "backing track",
}

func looksLikeCover(song apple.Song) bool {
	text := strings.ToLower(song.Name + " " + song.Album)
	for _, word := range coverWords {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

// Pick is a candidate that survived the shortlist, with the reason it was
// chosen. Keeping the two together is what lets the list say why a track is
// there without matching titles back up afterwards.
type Pick struct {
	Song apple.Song
	Why  string
}

// Choice is how many tracks to take and how to spread them.
type Choice struct {
	Count int
	// PerArtist caps how many tracks one artist can contribute. One is the
	// default: a queue with three songs by the same singer is a playlist, not
	// a recommendation.
	PerArtist int
	// PerLane caps how many tracks one scene can contribute, so the scene
	// somebody plays most cannot become the whole batch.
	PerLane int
}

func (c Choice) withDefaults() Choice {
	if c.Count <= 0 {
		c.Count = 10
	}
	if c.PerArtist <= 0 {
		c.PerArtist = 1
	}
	if c.PerLane <= 0 {
		// Half the batch at most, rounded up: five of ten, three of five.
		c.PerLane = maxInt(2, (c.Count+1)/2)
	}
	return c
}

// Choose has the model rank the shortlist, then enforces the caps itself.
//
// The model is good at the part that needs taste - which of sixty plausible
// tracks suits this listener now - and unreliable at the part that needs
// arithmetic, so its answer is a preference order and Go does the counting.
func Choose(ctx context.Context, model LanguageModel, profile Profile, candidates []Candidate, choice Choice) ([]Pick, error) {
	choice = choice.withDefaults()
	if len(candidates) == 0 {
		return nil, errors.New("no candidates to choose from")
	}

	system, user := rankPrompt(profile, candidates, choice)
	raw, err := model.JSON(ctx, "picks", pickSchema(), system, user)
	if err != nil {
		return nil, err
	}

	var reply struct {
		Picks []struct {
			Index int    `json:"index"`
			Why   string `json:"why"`
		} `json:"picks"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, fmt.Errorf("decoding the picks: %w", err)
	}

	used := map[int]bool{}
	artistCount := map[string]int{}
	laneCount := map[string]int{}
	picks := make([]Pick, 0, choice.Count)

	take := func(candidate Candidate, why string) bool {
		artist := strings.ToLower(firstArtist(candidate.Song.Artist))
		if artist != "" && artistCount[artist] >= choice.PerArtist {
			return false
		}
		if laneCount[candidate.Lane] >= choice.PerLane {
			return false
		}
		if artist != "" {
			artistCount[artist]++
		}
		laneCount[candidate.Lane]++
		picks = append(picks, Pick{Song: candidate.Song, Why: why})
		return true
	}

	for _, pick := range reply.Picks {
		if len(picks) == choice.Count {
			break
		}
		index := pick.Index - 1 // the prompt numbers the shortlist from one
		if index < 0 || index >= len(candidates) || used[index] {
			continue
		}
		used[index] = true
		take(candidates[index], strings.TrimSpace(pick.Why))
	}

	// The model is a preference, not a guarantee: it can return too few, or
	// pick an artist the cap already filled. The rest of the batch is drawn
	// from the shortlist in panel order, which is already balanced.
	fillPass := func(relax bool) {
		for index, candidate := range candidates {
			if len(picks) >= choice.Count {
				return
			}
			if used[index] {
				continue
			}
			if relax {
				// Nothing else is left: a scene cap is worth less than a
				// batch that fills.
				laneCount[candidate.Lane] = 0
			}
			if take(candidate, defaultWhy(candidate)) {
				used[index] = true
			}
		}
	}
	fillPass(false)
	if len(picks) < choice.Count {
		fillPass(true)
	}

	if len(picks) == 0 {
		return nil, errors.New("the model picked nothing that could be played")
	}
	return picks, nil
}

// defaultWhy is the reason attached to a track the model did not choose. It
// says where the track came from rather than pretending to judgement.
func defaultWhy(candidate Candidate) string {
	if candidate.Source == SourceCharts {
		return "On the storefront chart for " + candidate.Lane
	}
	return "A popular " + candidate.Lane + " track by " + firstArtist(candidate.Song.Artist)
}

// pickSchema is the shape the answer must take. strict is on in the client, so
// every property is required and nothing else is allowed.
func pickSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"picks": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"index": map[string]any{"type": "integer"},
						"why":   map[string]any{"type": "string"},
					},
					"required":             []string{"index", "why"},
					"additionalProperties": false,
				},
			},
		},
		"required":             []string{"picks"},
		"additionalProperties": false,
	}
}

// rankPrompt writes the two messages the model sees.
func rankPrompt(profile Profile, candidates []Candidate, choice Choice) (system, user string) {
	system = strings.Join([]string{
		"You are the music director of one person's radio station, choosing what",
		"plays next from a shortlist that the catalogue has already confirmed.",
		"",
		"You are given the listener's own history: what they played recently, the",
		"scenes they listen in, and the artists they play most. Then a numbered",
		"shortlist of real recordings: the popular songs of those artists and the",
		"storefront chart.",
		"",
		fmt.Sprintf("Choose %d tracks from the shortlist, by number.", choice.Count),
		fmt.Sprintf("At most %d track per artist, and at most %d from any one scene.", choice.PerArtist, choice.PerLane),
		"",
		"Build a set somebody would want to hear in one sitting. Most of it should",
		"come from the scenes they actually play, but not all from the one they play",
		"most: when their history has several scenes, include tracks from more than",
		"one of them. The number is the recording that will play, so the shortlist",
		"is the only source - never name a track yourself.",
		"",
		"Give each pick one short, specific reason, under fifteen words, that refers",
		"to the listener's own listening. No marketing language.",
	}, "\n")

	var lines []string
	lines = append(lines, "Listener")
	lines = append(lines, "Recently played, newest first:")
	for _, song := range profile.Recent[:minInt(len(profile.Recent), 25)] {
		line := "- " + song.Name + " | " + song.Artist
		if song.Album != "" {
			line += " | " + song.Album
		}
		lines = append(lines, line)
	}

	if len(profile.Lanes) > 0 {
		lines = append(lines, "", "Scenes:")
		for _, lane := range profile.Lanes[:minInt(len(profile.Lanes), 6)] {
			lines = append(lines, fmt.Sprintf("- %s (%d plays)", lane.Name, lane.Plays))
		}
	}
	if len(profile.Artists) > 0 {
		lines = append(lines, "", "Most played artists:")
		for _, artist := range profile.Artists[:minInt(len(profile.Artists), 10)] {
			lines = append(lines, fmt.Sprintf("- %s (%d)", artist.Name, artist.Times))
		}
	}
	if len(profile.Playlists) > 0 {
		lines = append(lines, "", "Playlists:")
		for _, playlist := range profile.Playlists[:minInt(len(profile.Playlists), 12)] {
			lines = append(lines, "- "+playlist)
		}
	}

	lines = append(lines, "", "Shortlist, by number:")
	for i, candidate := range candidates {
		song := candidate.Song
		line := fmt.Sprintf("%d. %s | %s - %s", i+1, candidate.Lane, song.Name, song.Artist)
		if song.Album != "" {
			line += " | " + song.Album
		}
		lines = append(lines, line)
	}

	lines = append(lines, "", fmt.Sprintf("Pick %d by number.", choice.Count))
	user = strings.Join(lines, "\n")
	return system, user
}

// firstArtist keeps the first name of a credit. Apple joins artists with
// commas and ampersands, and the model may or may not include the guests, so
// only the name that identifies the recording is compared.
func firstArtist(credit string) string {
	cut := strings.IndexAny(credit, ",&/")
	if featured := strings.Index(strings.ToLower(credit), " feat"); featured >= 0 && (cut < 0 || featured < cut) {
		cut = featured
	}
	if cut >= 0 {
		credit = credit[:cut]
	}
	return strings.TrimSpace(credit)
}

// normalise lowercases and drops punctuation, so "Don't Stop Me Now" and
// "Dont Stop Me Now" are the same title to the matcher. Apostrophes are
// dropped rather than turned into spaces, because a contraction would
// otherwise split into two words the catalogue's spelling does not have.
func normalise(text string) string {
	var builder strings.Builder
	space := false
	for _, char := range strings.ToLower(text) {
		switch {
		case char == '\'' || char == '\u2019':
			// Dropped: "don't" and "dont" are the same title.
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
			if space && builder.Len() > 0 {
				builder.WriteByte(' ')
			}
			space = false
			builder.WriteRune(char)
		default:
			space = true
		}
	}
	return builder.String()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
