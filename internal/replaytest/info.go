// Package replaytest supplies the Redis INFO sections missing from miniredis.
package replaytest

import (
	"strings"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
)

func SetArchiveInfo(instance *miniredis.Miniredis, identity string) {
	instance.Server().SetPreHook(func(peer *server.Peer, command string, arguments ...string) bool {
		if !strings.EqualFold(command, "info") || len(arguments) != 1 {
			return false
		}
		switch arguments[0] {
		case "server":
			peer.WriteBulk("# Server\r\nrun_id:" + identity + "\r\n")
		case "memory":
			peer.WriteBulk("# Memory\r\nmaxmemory:67108864\r\nmaxmemory_policy:noeviction\r\n")
		default:
			return false
		}
		return true
	})
}
