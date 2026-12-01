package model

import (
	"errors"
	"fmt"
	"slices"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GatekeepSystem string

const (
	GatekeepManual      GatekeepSystem = "manual"
	GatekeepConditional GatekeepSystem = "conditional"
)

// ResolveGatekeepSystem maps the legacy empty selection to manual.
func ResolveGatekeepSystem(system GatekeepSystem) (GatekeepSystem, error) {
	switch system {
	case "", GatekeepManual:
		return GatekeepManual, nil
	case GatekeepConditional:
		return GatekeepConditional, nil
	default:
		return "", fmt.Errorf("unknown Gatekeep system %q", system)
	}
}

type GatekeepConditionalSettings struct {
	GuildID               snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	Revision              uint64       `gorm:"not null"`
	GatekeepConfiguration `gorm:"embedded"`
	GatekeepPendingNotice `gorm:"embedded"`
}

type GatekeepPendingNotice struct {
	PendingMessageChannel snowflake.ID
	PendingMessage        string
}

type GatekeepConfiguration struct {
	PendingRole           snowflake.ID
	ApprovedRole          snowflake.ID
	ApprovedMessage       string
	ApprovedMessageV2     bool
	ApprovedMessageV2JSON string
}

type GatekeepRule struct {
	GuildID    snowflake.ID `gorm:"primaryKey;autoIncrement:false;uniqueIndex:idx_gatekeep_rule_position" json:"-"`
	ID         string       `gorm:"primaryKey" json:"id"`
	Position   int          `gorm:"uniqueIndex:idx_gatekeep_rule_position;not null" json:"-"`
	Name       string       `json:"name"`
	Enabled    bool         `json:"enabled"`
	Expression string       `json:"expression"`
}

// GatekeepConfig is the editable configuration for one explicitly targeted system.
type GatekeepConfig struct {
	GatekeepConfiguration
	GatekeepPendingNotice
	AddPendingOnJoin bool
	Revision         uint64
}

func (c GatekeepConfiguration) HasDistinctRoles(guildID snowflake.ID) bool {
	return c.PendingRole != 0 && c.ApprovedRole != 0 && c.PendingRole != c.ApprovedRole &&
		c.PendingRole != guildID && c.ApprovedRole != guildID
}

var ErrGatekeepStale = errors.New("the Gatekeep settings have changed; reopen the editor and try again")

type GatekeepStore struct{ DB *gorm.DB }

// Settings reads the current guild settings without creating a row.
func (s GatekeepStore) Settings(guildID snowflake.ID) (GuildSettings, error) {
	return gatekeepSettings(s.DB, guildID)
}

func gatekeepSettings(db *gorm.DB, guildID snowflake.ID) (GuildSettings, error) {
	state := GuildSettings{GuildID: guildID}
	err := db.Find(&state).Error
	return state, err
}

func (s GatekeepStore) Config(guildID snowflake.ID, system GatekeepSystem) (GatekeepConfig, []GatekeepRule, error) {
	var config GatekeepConfig
	var rules []GatekeepRule
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		settings, err := gatekeepSettings(tx, guildID)
		if err != nil {
			return err
		}
		config, rules, err = gatekeepConfig(tx, settings, system)
		return err
	})
	return config, rules, err
}

// Active reads the selector, configuration, and rules from the same snapshot.
func (s GatekeepStore) Active(guildID snowflake.ID) (GuildSettings, GatekeepSystem, GatekeepConfig, []GatekeepRule, error) {
	var settings GuildSettings
	var system GatekeepSystem
	var config GatekeepConfig
	var rules []GatekeepRule
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		settings, err = gatekeepSettings(tx, guildID)
		if err != nil || !settings.GatekeepEnabled {
			return err
		}
		system, err = ResolveGatekeepSystem(settings.GatekeepSystem)
		if err != nil {
			return err
		}
		config, rules, err = gatekeepConfig(tx, settings, system)
		return err
	})
	return settings, system, config, rules, err
}

func gatekeepConfig(tx *gorm.DB, settings GuildSettings, system GatekeepSystem) (GatekeepConfig, []GatekeepRule, error) {
	switch system {
	case GatekeepManual:
		return GatekeepConfig{
			GatekeepConfiguration: GatekeepConfiguration{
				PendingRole:           settings.GatekeepPendingRole,
				ApprovedRole:          settings.GatekeepApprovedRole,
				ApprovedMessage:       settings.GatekeepApprovedMessage,
				ApprovedMessageV2:     settings.GatekeepApprovedMessageV2,
				ApprovedMessageV2JSON: settings.GatekeepApprovedMessageV2Json,
			},
			AddPendingOnJoin: settings.GatekeepAddPendingRoleOnJoin,
			Revision:         settings.GatekeepManualRevision,
		}, nil, nil
	case GatekeepConditional:
		var conditional GatekeepConditionalSettings
		if err := tx.Find(&conditional, "guild_id = ?", settings.GuildID).Error; err != nil {
			return GatekeepConfig{}, nil, err
		}
		var rules []GatekeepRule
		err := tx.Where("guild_id = ?", settings.GuildID).Order("position").Find(&rules).Error
		return GatekeepConfig{GatekeepConfiguration: conditional.GatekeepConfiguration, GatekeepPendingNotice: conditional.GatekeepPendingNotice, Revision: conditional.Revision}, rules, err
	default:
		return GatekeepConfig{}, nil, fmt.Errorf("invalid Gatekeep configuration target %q", system)
	}
}

// SaveMaster changes the global enable flag and selector together. When
// activating conditional, the supplied revision binds the caller's role
// validation to the configuration that will be activated.
func (s GatekeepStore) SaveMaster(guildID snowflake.ID, enabled bool, selected GatekeepSystem, conditionalRevision uint64) error {
	system, err := ResolveGatekeepSystem(selected)
	if err != nil {
		return err
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		settings := GuildSettings{GuildID: guildID}
		if err := tx.FirstOrCreate(&settings).Error; err != nil {
			return err
		}
		if enabled && system == GatekeepConditional {
			config, _, err := gatekeepConfig(tx, settings, system)
			if err != nil {
				return err
			}
			if config.Revision != conditionalRevision {
				return ErrGatekeepStale
			}
			if !config.HasDistinctRoles(guildID) {
				return errors.New("conditional Gatekeep requires distinct pending and approved roles")
			}
		}
		return tx.Model(&settings).Updates(map[string]any{"gatekeep_enabled": enabled, "gatekeep_system": system}).Error
	})
}

// SaveConfig writes one system's configuration at the expected revision. A
// nil rules pointer preserves existing rules. An empty list clears them.
// Callers validate expressions and Discord role assignability before saving.
func (s GatekeepStore) SaveConfig(guildID snowflake.ID, target GatekeepSystem, config GatekeepConfig, rules *[]GatekeepRule) error {
	return s.DB.Transaction(func(tx *gorm.DB) error {
		settings := GuildSettings{GuildID: guildID}
		if err := tx.FirstOrCreate(&settings).Error; err != nil {
			return err
		}
		current, _, err := gatekeepConfig(tx, settings, target)
		if err != nil {
			return err
		}
		if current.Revision != config.Revision {
			return ErrGatekeepStale
		}
		if target == GatekeepManual {
			if rules != nil {
				return errors.New("manual Gatekeep has no rules")
			}
			return tx.Model(&settings).Updates(map[string]any{
				"gatekeep_pending_role":             config.PendingRole,
				"gatekeep_approved_role":            config.ApprovedRole,
				"gatekeep_add_pending_role_on_join": config.AddPendingOnJoin,
				"gatekeep_approved_message":         config.ApprovedMessage,
				"gatekeep_approved_message_v2":      config.ApprovedMessageV2,
				"gatekeep_approved_message_v2_json": config.ApprovedMessageV2JSON,
				"gatekeep_manual_revision":          config.Revision + 1,
			}).Error
		}
		if settings.GatekeepEnabled && settings.GatekeepSystem == GatekeepConditional && !config.HasDistinctRoles(guildID) {
			return errors.New("conditional Gatekeep requires distinct pending and approved roles")
		}
		row := GatekeepConditionalSettings{
			GuildID: guildID, Revision: config.Revision + 1, GatekeepConfiguration: config.GatekeepConfiguration,
			GatekeepPendingNotice: config.GatekeepPendingNotice,
		}
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil || rules == nil {
			return err
		}
		if err := tx.Where("guild_id = ?", guildID).Delete(&GatekeepRule{}).Error; err != nil {
			return err
		}
		ordered := slices.Clone(*rules)
		for i := range ordered {
			ordered[i].GuildID = guildID
			ordered[i].Position = i
		}
		if len(ordered) == 0 {
			return nil
		}
		return tx.Create(&ordered).Error
	})
}

// GatekeepMasterChange binds a combined settings-command write to the
// selector that was used when preparing and validating the candidate.
type GatekeepMasterChange struct {
	PreviousEnabled     bool
	PreviousSystem      GatekeepSystem
	Enabled             bool
	System              GatekeepSystem
	ConditionalRevision uint64
}

func (s GatekeepStore) SaveSettings(guild snowflake.ID, target GatekeepSystem, config *GatekeepConfig, master *GatekeepMasterChange) error {
	return s.DB.Transaction(func(tx *gorm.DB) error {
		store := GatekeepStore{DB: tx}
		if master != nil {
			current, err := store.Settings(guild)
			if err != nil {
				return err
			}
			if current.GatekeepEnabled != master.PreviousEnabled || current.GatekeepSystem != master.PreviousSystem {
				return ErrGatekeepStale
			}
			if !master.Enabled || master.System != GatekeepConditional {
				if err := store.SaveMaster(guild, master.Enabled, master.System, master.ConditionalRevision); err != nil {
					return err
				}
			}
		}
		if config != nil {
			if err := store.SaveConfig(guild, target, *config, nil); err != nil {
				return err
			}
		}
		if master != nil && master.Enabled && master.System == GatekeepConditional {
			return store.SaveMaster(guild, true, master.System, master.ConditionalRevision)
		}
		return nil
	})
}
