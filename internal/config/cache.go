package config

import "cmp"

// Cache is [cache]: how much this machine's kith-proxy keeps of its bridge's history
// (planning/design-desktop-cache.md, decision 5). config.toml's is every device's; a
// device's own overrides it key by key. 0 or unset is the default.
type Cache struct {
	// TextMaxMB is how many megabytes of messages the store keeps, the oldest trimmed
	// first across every room.
	TextMaxMB int `toml:"text_max_mb"`
	// PreviewsMaxMB is how many megabytes of pictures' previews the store keeps, the
	// oldest trimmed first.
	PreviewsMaxMB int `toml:"previews_max_mb"`
}

// Over is c with each key it leaves unset taken from shared: a device's over the bridge's.
func (c Cache) Over(shared Cache) Cache {
	return Cache{
		TextMaxMB:     cmp.Or(c.TextMaxMB, shared.TextMaxMB),
		PreviewsMaxMB: cmp.Or(c.PreviewsMaxMB, shared.PreviewsMaxMB),
	}
}
