package user_hook

// Publish stores next as the active setting. Tests use it to pin a switch
// without writing the process-wide option group.
func Publish(next Setting) {
	active.Store(normalize(next))
}
