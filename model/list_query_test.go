package model

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOrderedListAcrossBatches(t *testing.T) {
	resetPricingEndpointTestTables(t)
	groupNames := make([]string, listQueryBatchSize+1)
	tags := make([]*string, len(groupNames))
	for index := range groupNames {
		groupNames[index] = fmt.Sprintf("tag-%03d", len(groupNames)-index)
		tags[index] = &groupNames[index]
	}
	for _, index := range []int{0, listQueryBatchSize} {
		id := index + 1
		require.NoError(t, DB.Create(&Channel{Id: id, Name: groupNames[index], Tag: tags[index]}).Error)
		require.NoError(t, DB.Create(&Ability{Group: groupNames[index], Model: groupNames[index], ChannelId: id, Enabled: true}).Error)
	}
	count := 0
	const callback = "test:batch_count"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if !tx.DryRun {
			count++
		}
	}))
	t.Cleanup(func() { require.NoError(t, DB.Callback().Query().Remove(callback)) })
	rows, err := GetChannelsByOrderedTags(DB.Model(&Channel{}), tags, ChannelSortOptions{})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, 2, count)
	require.Equal(t, []string{groupNames[0], groupNames[listQueryBatchSize]}, []string{rows[0].Name, rows[1].Name})
	require.Equal(t, []string{rows[0].Name, rows[1].Name}, GetEnabledModelsForGroups(groupNames))
	require.Equal(t, 4, count)
}
