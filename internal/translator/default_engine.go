//go:build standalone_translator

package translator

func newEngine(resolver IDResolver, caps ModelCapabilityLookup) Engine {
	return &BuiltinEngine{
		IDResolver:   resolver,
		Capabilities: caps,
	}
}
