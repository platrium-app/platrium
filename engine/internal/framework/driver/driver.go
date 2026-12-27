// Package driver is the pattern for everything the engine can get from more than
// one product, such as its database and its key-value store.
//
// Such a package has a Config that names the chosen driver, and a Registry with
// all of them. The rules in internal/config only see what drivers say about
// themselves, so a new driver needs no change there.
package driver

import "context"

// Driver is one way to provide a resource of type T, before it is opened.
type Driver[T any] interface {
	Kind
	// Check returns what is wrong with the driver's own settings.
	Check() []string
	Open(ctx context.Context) (T, error)
}

// Kind is what a driver says about itself whether or not it was chosen, so it
// must not depend on any settings.
type Kind interface {
	// Shareable says whether several processes can use the resource at once.
	Shareable() bool
}

// Registry has the constructor of every driver, by name. C is the Config of the
// package, chosen driver or not.
type Registry[C, T any] map[string]func(C) Driver[T]

// Kinds returns every driver, without settings.
func (r Registry[C, T]) Kinds() map[string]Kind {
	var none C
	kinds := make(map[string]Kind, len(r))
	for name, build := range r {
		kinds[name] = build(none)
	}
	return kinds
}

// Check returns what is wrong with the settings of one driver. The settings of
// the others don't matter. An unknown name is not reported here.
func (r Registry[C, T]) Check(name string, c C) []string {
	if build, ok := r[name]; ok {
		return build(c).Check()
	}
	return nil
}
