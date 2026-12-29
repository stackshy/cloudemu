// Package redis provides an opt-in real Redis cache engine (backed by
// in-process miniredis servers) that backs CloudEmu's cache instances, so
// clients can run real Redis commands against the emulator instead of a
// synthetic endpoint. Wire it in with config.WithCacheEngine(redis.New()).
package redis

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"

	"github.com/alicebob/miniredis/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/contrib/realengine/internal/rtaddr"
)

// The ports of caches that other hosts reach.
const (
	firstPort = 6379
	maxPorts  = 100
)

// Redis is a config.CacheEngine backed by real in-process Redis servers
// (miniredis), one per provisioned cache. Clients connect over the real Redis
// protocol and run real commands, no Docker. Safe for concurrent use.
type Redis struct {
	listen rtaddr.Listen

	mu      sync.Mutex
	servers map[string]*miniredis.Miniredis // cacheID -> server
}

// New returns a Redis cache engine. Each provisioned cache gets its own
// isolated in-process Redis server, on a free port of the loopback interface.
func New() *Redis { return NewOn("") }

// NewOn is New for servers that listen on host: an address of this machine, or
// 0.0.0.0 for all of them. The caches then get the ports from 6379 upwards, one
// each, so a container can publish them.
func NewOn(host string) *Redis {
	return &Redis{listen: rtaddr.New(host), servers: map[string]*miniredis.Miniredis{}}
}

// Provision starts a real Redis server for the cache and returns its address.
// For a cache that already runs, it only sets the password.
func (r *Redis) Provision(_ context.Context, req config.CacheProvisionRequest) (config.ProvisionResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if srv, ok := r.servers[req.CacheID]; ok {
		srv.RequireAuth(req.AuthToken)

		return r.addr(srv), nil
	}

	srv, err := r.start(req.AuthToken)
	if err != nil {
		return config.ProvisionResult{}, err
	}

	r.servers[req.CacheID] = srv

	return r.addr(srv), nil
}

// Deprovision stops the Redis server backing the cache. No-op if unknown.
func (r *Redis) Deprovision(_ context.Context, cacheID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	srv, ok := r.servers[cacheID]
	if !ok {
		return nil
	}

	srv.Close()
	delete(r.servers, cacheID)

	return nil
}

// ResetEngine stops every running Redis server. Each cache is its own
// in-process server, so this empties the engine; the next Provision starts a
// fresh one.
func (r *Redis) ResetEngine(context.Context) error { return r.Close() }

// Close stops every running Redis server. Safe to call more than once.
func (r *Redis) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for id, srv := range r.servers {
		srv.Close()
		delete(r.servers, id)
	}

	return nil
}

// start runs a server on the first free port of the published range, or on a
// random port when only this machine connects. The password is set before the
// first client can connect.
func (r *Redis) start(token string) (*miniredis.Miniredis, error) {
	if r.listen.Loopback() {
		srv := miniredis.NewMiniRedis()
		srv.RequireAuth(token)

		err := srv.Start()

		return srv, err
	}

	var errs error

	for port := firstPort; port < firstPort+maxPorts; port++ {
		if err := r.listen.CheckFree(port); err != nil {
			errs = err

			continue
		}

		srv := miniredis.NewMiniRedis()
		srv.RequireAuth(token)

		err := srv.StartAddr(net.JoinHostPort(r.listen.Host(), strconv.Itoa(port)))
		if err == nil {
			return srv, nil
		}

		errs = err
	}

	return nil, fmt.Errorf("no free port from %d to %d: %w", firstPort, firstPort+maxPorts-1, errs)
}

func (r *Redis) addr(srv *miniredis.Miniredis) config.ProvisionResult {
	port, _ := strconv.Atoi(srv.Port())

	return config.ProvisionResult{Host: r.listen.Endpoint(), Port: port}
}

// staticCacheEngineCheck asserts Redis satisfies the config.CacheEngine contract.
var (
	_ config.CacheEngine    = (*Redis)(nil)
	_ config.EngineResetter = (*Redis)(nil)
)
