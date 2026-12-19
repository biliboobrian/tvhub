package store

import (
	"slices"
	"sort"
	"strings"

	"tvhub/internal/probe"
)

// firstNumber is the three-digit number of the first channel name.
const firstNumber = 100

// GroupKey is what channels of the same name share.
func GroupKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// Published reports whether the channel is part of the output M3U: switched
// on, with at least one source that may play.
func (c Channel) Published() bool {
	if !c.Enabled {
		return false
	}
	for _, src := range c.Sources {
		if src.Enabled && !src.Mismatch {
			return true
		}
	}
	return false
}

func bitrateRank(class string) int { return slices.Index(probe.Bitrates, class) }
func qualityRank(q string) int     { return slices.Index(probe.Qualities, q) }

// better orders the channels of one name, best characteristics first.
func better(a, b Channel) bool {
	if x, y := qualityRank(a.Quality), qualityRank(b.Quality); x != y {
		return x > y
	}
	if a.FPS != b.FPS {
		return a.FPS > b.FPS
	}
	if x, y := bitrateRank(a.Bitrate), bitrateRank(b.Bitrate); x != y {
		return x > y
	}
	if a.Lang != b.Lang {
		return a.Lang != "" && (b.Lang == "" || a.Lang < b.Lang)
	}
	return a.ID < b.ID
}

// numberChannels orders the channels by name then by quality, and numbers
// them. A number has four digits: three for the name, shared by all the
// channels of that name, and one for the quality, 1 being the best on
// offer ("TF1" first of the list: 1001 FHD 50 i/s, 1002 FHD 25 i/s,
// 1003 HD). Only published channels count, so the numbers leave no gap:
// they are worked out again whenever a channel is switched on or off.
// A name with more than nine published channels takes the next number too.
func numberChannels(chans []Channel) []Channel {
	type group struct {
		key   string
		pos   int
		chans []Channel
	}
	byKey := map[string]*group{}
	var groups []*group
	for _, c := range chans {
		k := GroupKey(c.Name)
		g := byKey[k]
		if g == nil {
			g = &group{key: k, pos: c.pos}
			byKey[k] = g
			groups = append(groups, g)
		}
		g.pos = min(g.pos, c.pos)
		g.chans = append(g.chans, c)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].pos != groups[j].pos {
			return groups[i].pos < groups[j].pos
		}
		return groups[i].key < groups[j].key
	})
	out := make([]Channel, 0, len(chans))
	base := firstNumber
	for rank, g := range groups {
		sort.SliceStable(g.chans, func(i, j int) bool { return better(g.chans[i], g.chans[j]) })
		n := 0
		for _, c := range g.chans {
			c.Position, c.Number = rank+1, 0
			if c.Published() {
				c.Number = (base+n/9)*10 + n%9 + 1
				n++
			}
			out = append(out, c)
		}
		base += (n + 8) / 9
	}
	return out
}

// MoveGroup gives the channels named like name the rank-th place (from 1)
// among the channel names.
func (s *Store) MoveGroup(name string, rank int) error {
	chans, err := s.ListChannels()
	if err != nil {
		return err
	}
	var keys []string
	for _, c := range chans {
		if k := GroupKey(c.Name); len(keys) == 0 || keys[len(keys)-1] != k {
			keys = append(keys, k)
		}
	}
	key := GroupKey(name)
	from := slices.Index(keys, key)
	if from < 0 {
		return ErrNotFound
	}
	keys = slices.Delete(keys, from, from+1)
	keys = slices.Insert(keys, max(0, min(rank-1, len(keys))), key)
	pos := make(map[string]int, len(keys))
	for i, k := range keys {
		pos[k] = i + 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range chans {
		if _, err := tx.Exec(`UPDATE channels SET number = ? WHERE id = ?`, pos[GroupKey(c.Name)], c.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
