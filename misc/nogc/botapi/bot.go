// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command botapi exercises a real Fiber router and the Disgo Gateway
// decoder against synthetic events. No Discord account or token is used.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"sync"

	"github.com/disgoorg/disgo/gateway"
	"github.com/gofiber/fiber/v3"
)

type GuildInfo struct {
	ID     string   `json:"id"`
	Author string   `json:"author"`
	Roles  []string `json:"roles"`
	Tags   []string `json:"tags"`
}

type ServiceInfo struct {
	Ready  bool  `json:"ready"`
	Shards []int `json:"shards"`
}

type StatusModel struct {
	Counts   map[string]int         `json:"counts"`
	Services map[string]ServiceInfo `json:"services"`
	Guilds   []GuildInfo            `json:"guilds"`
	Events   int                    `json:"events"`
}

const guildCount = 8

func frames() [][]byte {
	var out [][]byte
	for i := range guildCount {
		out = append(out, []byte(fmt.Sprintf(`{"op":0,"s":%d,"t":"MESSAGE_CREATE","d":{"id":"99%d","channel_id":"101","guild_id":"10%d","author":{"id":"205","username":"user-%d"},"content":"status","member":{"roles":["41","42","43"]},"embeds":[{"title":"probe","fields":[{"name":"tag","value":"east<&>"},{"name":"region","value":"eu-%d"}]}]}}`, i+1, i, i, i, i)))
	}
	return out
}

// Guild records become immutable before publication. A snapshot owns
// its count map and its list of guilds.
type cache struct {
	mu     sync.RWMutex
	counts map[string]int
	guilds map[string]GuildInfo
	events int
}

func newCache() *cache {
	return &cache{counts: make(map[string]int), guilds: make(map[string]GuildInfo)}
}

func (c *cache) consume(frame []byte) error {
	var msg gateway.Message
	if err := json.Unmarshal(frame, &msg); err != nil {
		return err
	}
	event, ok := msg.D.(gateway.EventMessageCreate)
	if !ok || event.GuildID == nil || event.Member == nil || event.Author.Username == "" {
		return errors.New("expected a guild MESSAGE_CREATE")
	}
	g := GuildInfo{ID: event.GuildID.String(), Author: event.Author.Username}
	for _, role := range event.Member.RoleIDs {
		g.Roles = append(g.Roles, role.String())
	}
	for _, embed := range event.Embeds {
		for _, field := range embed.Fields {
			g.Tags = append(g.Tags, field.Value)
		}
	}
	c.mu.Lock()
	c.counts[g.ID]++
	c.guilds[g.ID] = g
	c.events++
	c.mu.Unlock()
	return nil
}

func (c *cache) status() StatusModel {
	v := StatusModel{Counts: make(map[string]int), Services: make(map[string]ServiceInfo)}
	c.mu.RLock()
	v.Events = c.events
	for id, g := range c.guilds {
		v.Guilds = append(v.Guilds, g)
		v.Counts[id] = c.counts[id]
	}
	c.mu.RUnlock()
	sort.Slice(v.Guilds, func(i, j int) bool { return v.Guilds[i].ID < v.Guilds[j].ID })
	for _, name := range []string{"gateway", "cache", "http"} {
		v.Services[name] = ServiceInfo{Ready: true, Shards: []int{0, 1, 2, 3}}
	}
	return v
}

// Use the same real router for tests, profiles and the soak workload.
func (c *cache) app() *fiber.App {
	app := fiber.New()
	app.Get("/v1/status", func(ctx fiber.Ctx) error { return ctx.JSON(c.status()) })
	app.Post("/v1/events", func(ctx fiber.Ctx) error {
		if err := c.consume(ctx.Body()); err != nil {
			return ctx.SendStatus(400)
		}
		return ctx.JSON(c.status())
	})
	return app
}

func validate(v StatusModel) error {
	if len(v.Guilds) != guildCount || len(v.Counts) != guildCount || len(v.Services) != 3 {
		return fmt.Errorf("unexpected collection size: %+v", v)
	}
	sum := 0
	for i, g := range v.Guilds {
		n := strconv.Itoa(i)
		if g.ID != "10"+n || g.Author != "user-"+n || !slices.Equal(g.Roles, []string{"41", "42", "43"}) || !slices.Equal(g.Tags, []string{"east<&>", "eu-" + n}) || v.Counts[g.ID] < 1 {
			return fmt.Errorf("invalid guild: %+v", g)
		}
		sum += v.Counts[g.ID]
	}
	for _, name := range []string{"gateway", "cache", "http"} {
		svc := v.Services[name]
		if !svc.Ready || !slices.Equal(svc.Shards, []int{0, 1, 2, 3}) {
			return fmt.Errorf("invalid service: %s", name)
		}
	}
	if v.Events != sum {
		return fmt.Errorf("torn snapshot: events=%d counts=%d", v.Events, sum)
	}
	return nil
}
