package stale // want `allowedFuncs entry "stale.gone" names no function of this package` `allowedFuncs entry "stale.store.gone" names no function of this package` `allowedFuncs entry "stale.nothere.m" names no function of this package`

type store struct{}

func (store) here() {}

func present() {}
