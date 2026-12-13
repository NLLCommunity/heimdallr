package votekick

import (
	"crypto/rand"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

type ballot struct {
	id                string
	guildID, targetID snowflake.ID
	openerID          snowflake.ID
	joinedAt          time.Time
	openedAt          time.Time
	expiresAt         time.Time
	window            time.Duration
	requiredVotes     int
	disableGeneration uint64
}

func (b ballot) allows(member *discord.Member) bool {
	return voterEligible(member, b.guildID, b.targetID, b.openedAt, b.window)
}

type ballotPhase uint8

const (
	ballotReserved ballotPhase = iota
	ballotActive
	ballotClaimed
)

type ballotEntry struct {
	ballot
	phase  ballotPhase
	votes  map[snowflake.ID]struct{}
	notice *moderatorNotice
}

type ballotStore struct {
	mu      sync.Mutex
	entries map[string]*ballotEntry
}

func newBallotStore() *ballotStore {
	return &ballotStore{entries: make(map[string]*ballotEntry)}
}

// prune runs under mu. A claimed ballot keeps its reservation until the kick
// resolves, even if the deadline or settings change during the REST request.
func (s *ballotStore) prune(settings model.VotekickSettings, now time.Time) {
	for id, entry := range s.entries {
		if entry.phase == ballotClaimed {
			continue
		}
		if !now.Before(entry.expiresAt) ||
			(entry.guildID == settings.GuildID && entry.disableGeneration < settings.DisableGeneration) {
			delete(s.entries, id)
		}
	}
}

func (s *ballotStore) reserve(settings model.VotekickSettings, targetID, openerID snowflake.ID, joinedAt, now time.Time) (b ballot, created, active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(settings, now)

	if !settings.Enabled {
		return ballot{}, false, false
	}
	for _, entry := range s.entries {
		if entry.guildID == settings.GuildID && entry.targetID == targetID && entry.joinedAt.Equal(joinedAt) {
			return entry.ballot, false, entry.phase == ballotActive && entry.disableGeneration == settings.DisableGeneration
		}
	}
	b = ballot{
		id: rand.Text(), guildID: settings.GuildID, targetID: targetID, openerID: openerID, joinedAt: joinedAt,
		openedAt: now, expiresAt: now.Add(settings.VotingPeriod()), window: settings.NewcomerWindow(),
		requiredVotes: settings.RequiredVotes, disableGeneration: settings.DisableGeneration,
	}
	s.entries[b.id] = &ballotEntry{ballot: b}
	return b, true, false
}

func (s *ballotStore) activate(settings model.VotekickSettings, id string, notice *moderatorNotice, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(settings, now)

	entry := s.entries[id]
	if !entry.matches(settings) || entry.phase != ballotReserved {
		return false
	}
	entry.phase = ballotActive
	entry.votes = map[snowflake.ID]struct{}{entry.openerID: {}}
	entry.notice = notice
	return true
}

func (s *ballotStore) close(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, id)
}

func (e *ballotEntry) matches(settings model.VotekickSettings) bool {
	return settings.Enabled && e != nil && e.guildID == settings.GuildID && e.disableGeneration == settings.DisableGeneration
}

func (s *ballotStore) list(settings model.VotekickSettings, member *discord.Member, now time.Time) []ballot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(settings, now)

	var ballots []ballot
	for _, entry := range s.entries {
		if entry.matches(settings) && entry.phase == ballotActive && entry.allows(member) {
			ballots = append(ballots, entry.ballot)
		}
	}
	return ballots
}

type voteStatus uint8

const (
	voteUnavailable voteStatus = iota
	voteDuplicate
	voteRecorded
	voteClaimed
)

type voteResult struct {
	status   voteStatus
	ballot   ballot
	notice   *moderatorNotice
	voterIDs []snowflake.ID
}

func (s *ballotStore) cast(settings model.VotekickSettings, id string, member *discord.Member, now time.Time) voteResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(settings, now)

	entry := s.entries[id]
	if !entry.matches(settings) || entry.phase != ballotActive || !entry.allows(member) {
		return voteResult{status: voteUnavailable}
	}
	if _, voted := entry.votes[member.User.ID]; voted {
		return voteResult{status: voteDuplicate}
	}
	entry.votes[member.User.ID] = struct{}{}
	result := voteResult{
		status: voteRecorded, ballot: entry.ballot, notice: entry.notice,
		voterIDs: slices.Sorted(maps.Keys(entry.votes)),
	}
	if len(entry.votes) >= entry.requiredVotes {
		entry.phase = ballotClaimed
		result.status = voteClaimed
	}
	return result
}
