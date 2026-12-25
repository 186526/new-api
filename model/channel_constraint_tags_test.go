package model

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelTagsFilter(t *testing.T) {
	tests := []struct {
		name   string
		tag    string
		filter dto.ChannelFilter
		want   bool
	}{
		{"match listed tag", "fast", dto.ChannelFilter{Kind: dto.FilterChannelTags, ChannelTags: []string{"fast", "cheap"}, MatchChannelTags: true}, true},
		{"trimmed match", "fast", dto.ChannelFilter{Kind: dto.FilterChannelTags, ChannelTags: []string{" fast "}, MatchChannelTags: true}, true},
		{"case differs", "Fast", dto.ChannelFilter{Kind: dto.FilterChannelTags, ChannelTags: []string{"fast"}, MatchChannelTags: true}, false},
		{"unlisted tag with match on", "slow", dto.ChannelFilter{Kind: dto.FilterChannelTags, ChannelTags: []string{"fast"}, MatchChannelTags: true}, false},
		{"untagged channel with empty list", "", dto.ChannelFilter{Kind: dto.FilterChannelTags, ChannelTags: []string{""}, MatchChannelTags: true}, true},
		{"excluded tag with match off", "fast", dto.ChannelFilter{Kind: dto.FilterChannelTags, ChannelTags: []string{"fast"}, MatchChannelTags: false}, false},
		{"kept tag with match off", "slow", dto.ChannelFilter{Kind: dto.FilterChannelTags, ChannelTags: []string{"fast"}, MatchChannelTags: false}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			channel := Channel{}
			channel.SetTag(tc.tag)
			assert.Equal(t, tc.want, channelMatchesFilter(&channel, "gpt-4", tc.filter))
		})
	}
}

func TestChannelSatisfiesChannelTagsFilter(t *testing.T) {
	channel := Channel{}
	channel.SetTag("fast")

	ok, kind := ChannelSatisfiesFilters(&channel, "gpt-4", []dto.ChannelFilter{
		{Kind: dto.FilterChannelTags, ChannelTags: []string{"fast"}, MatchChannelTags: true},
	})
	require.True(t, ok)
	assert.Empty(t, kind)

	ok, kind = ChannelSatisfiesFilters(&channel, "gpt-4", []dto.ChannelFilter{
		{Kind: dto.FilterChannelTags, ChannelTags: []string{"fast"}, MatchChannelTags: false},
	})
	assert.False(t, ok)
	assert.Equal(t, dto.FilterChannelTags, kind)
}
