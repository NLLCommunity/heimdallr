package gatekeep

import (
	"container/list"
	"sync"

	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

var committedPolicies = newPolicyCache(128)

type policyCache struct {
	mu       sync.Mutex
	capacity int
	lru      list.List
	byGuild  map[snowflake.ID]*list.Element
}

type cachedPolicy struct {
	guild    snowflake.ID
	revision uint64
	schema   int
	policy   CompiledRules
}

func newPolicyCache(capacity int) *policyCache {
	return &policyCache{capacity: capacity, byGuild: make(map[snowflake.ID]*list.Element)}
}

func (c *policyCache) committed(guild snowflake.ID, revision uint64, rules []model.GatekeepRule) CompiledRules {
	c.mu.Lock()
	if element := c.byGuild[guild]; element != nil {
		cached := element.Value.(cachedPolicy)
		if cached.revision == revision && cached.schema == InputSchemaVersion {
			c.lru.MoveToFront(element)
			c.mu.Unlock()
			return cached.policy
		}
	}
	c.mu.Unlock()

	policy := CompileRules(rules)
	c.mu.Lock()
	defer c.mu.Unlock()
	if element := c.byGuild[guild]; element != nil {
		cached := element.Value.(cachedPolicy)
		if cached.revision > revision {
			return policy // An older in-flight admission must not replace a newer entry.
		}
		if cached.revision == revision && cached.schema == InputSchemaVersion {
			return cached.policy
		}
		c.remove(element)
	}
	c.byGuild[guild] = c.lru.PushFront(cachedPolicy{guild, revision, InputSchemaVersion, policy})
	if c.lru.Len() > c.capacity {
		c.remove(c.lru.Back())
	}
	return policy
}

func (c *policyCache) invalidate(guild snowflake.ID, revision uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if element := c.byGuild[guild]; element != nil && element.Value.(cachedPolicy).revision < revision {
		c.remove(element)
	}
}

func (c *policyCache) remove(element *list.Element) {
	delete(c.byGuild, element.Value.(cachedPolicy).guild)
	c.lru.Remove(element)
}

// SaveConfiguration persists a validated configuration and discards compiled
// programs for earlier revisions once the transaction has succeeded.
func SaveConfiguration(store model.GatekeepStore, guild snowflake.ID, target model.GatekeepSystem, config model.GatekeepConfig, rules *[]model.GatekeepRule) error {
	if err := store.SaveConfig(guild, target, config, rules); err != nil {
		return err
	}
	if target == model.GatekeepConditional {
		committedPolicies.invalidate(guild, config.Revision+1)
	}
	return nil
}
