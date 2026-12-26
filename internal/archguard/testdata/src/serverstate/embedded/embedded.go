// archguard:path server/fixturekit
package fixturekit

// App embeds its current set. Embedding must not hide the state that App's
// methods write through the set: each field is reported in the struct that
// declares it.
type App struct {
	name string
	*set // want
	base[string]
}

type set struct {
	targets  map[string]string
	sessions map[string]string // want
	byPath   map[string]string // want
	deeper
}

// deeper is embedded two levels down; its name is shadowed by App's.
type deeper struct {
	hits int // want
	name string
}

type base[T any] struct {
	last T // want
	zero T
}

func New(targets map[string]string) *App {
	return &App{set: &set{targets: targets, sessions: map[string]string{}, byPath: map[string]string{}}}
}

// Remember writes a promoted field of the embedded pointer.
func (a *App) Remember(id, v string) {
	a.sessions[id] = v
	a.hits++
	a.last = v
}

// Route writes a field of the embedded struct by its full path.
func (a *App) Route(path, v string) { a.set.byPath[path] = v }

// Swap makes a filled set the current one.
func (a *App) Swap(fresh *set) { a.set = fresh }

// Target only reads.
func (a *App) Target(k string) string { return a.name + a.targets[k] + a.zero }
