package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAStoppedReplyNamesTheChangeThatKeepsRunning(t *testing.T) {
	cases := map[string]struct {
		reply ChatReply
		want  string
	}{
		"nothing started": {ChatReply{Stopped: true}, "Stopped."},
		"scale": {
			ChatReply{ChangeStarted: true, ChangeTool: "scale_database", ChangeDatabase: "orders-dev"},
			"Stopped. The scaling of orders-dev was already started and keeps running. You can follow it in Activity.",
		},
		"delete": {
			ChatReply{ChangeStarted: true, ChangeTool: "delete_database", ChangeDatabase: "orders-dev"},
			"Stopped. The deletion of orders-dev was already started and keeps running. You can follow it in Activity.",
		},
		"a change with no database": {
			ChatReply{ChangeStarted: true, ChangeTool: "set_backup_schedule"},
			"Stopped. The backup schedule change was already started and keeps running. You can follow it in Activity.",
		},
		"an unknown tool": {
			ChatReply{ChangeStarted: true, ChangeTool: "other", ChangeDatabase: "orders-dev"},
			"Stopped. The change of orders-dev was already started and keeps running. You can follow it in Activity.",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, stoppedSentence(&tc.reply))
		})
	}
}
