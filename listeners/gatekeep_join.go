package listeners

import (
	"fmt"
	"log/slog"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
)

func OnModerationUserJoin(e *events.GuildMemberJoin) {
	shared, manual, conditional, err := model.GetGatekeepJoinPolicy(e.GuildID)
	waiting := shouldWaitForOnboarding(shared, e.Member)
	conditionalEnabled := shared.Method == model.GatekeepConditional && shared.Enabled
	joinedAt := e.Member.JoinedAt
	if joinedAt != nil && !joinedAt.IsZero() {
		if conditionalEnabled && joinedAt.UnixMilli() < shared.ConditionalSinceMS {
			return
		}
		if shared.GuildID != 0 {
			claimed, claimErr := model.ClaimGatekeepJoin(e.GuildID, e.Member.User.ID, *joinedAt, waiting)
			if claimErr != nil {
				err = claimErr
			} else if !claimed {
				return
			}
		}
	} else if conditionalEnabled {
		err = fmt.Errorf("cannot identify Conditional membership without a join timestamp")
	}

	var failedChecks []string
	if err != nil {
		slog.Warn("failed to process Gatekeep join", "guild_id", e.GuildID, "user_id", e.Member.User.ID, "error", err)
		if conditionalEnabled && shared.HasDistinctRoles() && !slices.Contains(e.Member.RoleIDs, shared.ApprovedRole) {
			assignGatekeepPendingRole(e.GenericGuildMember, shared.PendingRole, e.Member.RoleIDs)
		}
	} else if waiting {
		assignGatekeepPendingRole(e.GenericGuildMember, shared.PendingRole, e.Member.RoleIDs)
		return
	} else {
		failedChecks = applyGatekeep(e.GenericGuildMember, shared, manual, conditional, e.Member.RoleIDs)
	}
	sendModeratorJoinAlert(e.GenericGuildMember, failedChecks)
}

func applyGatekeep(e *events.GenericGuildMember, shared model.GatekeepSettings, manual model.ManualGatekeepSettings, conditional model.ConditionalGatekeepSettings, currentRoles []snowflake.ID) []string {
	method, err := resolveGatekeepJoinMethod(shared, manual, conditional)
	if err != nil {
		slog.Warn("failed to resolve Gatekeep method", "guild_id", e.GuildID, "error", err)
		return nil
	}
	// Onboarding rules use the event roles, but approval may have changed since then.
	if shared.Method == model.GatekeepConditional && slices.Contains(currentRoles, shared.ApprovedRole) {
		return nil
	}
	decision := method.decideJoin(e.Member)
	for _, ruleError := range decision.Errors {
		slog.Warn("failed to evaluate Gatekeep rule", "guild_id", e.GuildID, "user_id", e.Member.User.ID, "error", ruleError)
	}
	if decision.Admit {
		approved, err := gatekeep.ApproveMember(e.Client().Rest, e.GuildID, e.Member.User.ID, shared,
			slices.Contains(currentRoles, shared.PendingRole), "Conditional Gatekeep automatic admission")
		if err == nil {
			annotation := gatekeep.AutomaticApprovalLabel(shared.HideApprovalAttribution)
			if err := gatekeep.SendNotice(e.Client(), e.GuildID, e.Member, conditional.Admission, annotation); err != nil {
				slog.Warn("failed to send Gatekeep admission notice", "guild_id", e.GuildID, "user_id", e.Member.User.ID, "error", err)
			}
			return nil
		}
		slog.Warn("failed to complete Gatekeep approval", "guild_id", e.GuildID, "user_id", e.Member.User.ID, "error", err)
		if approved {
			return nil
		}
	}

	if decision.pendingRole == 0 || !assignGatekeepPendingRole(e, decision.pendingRole, currentRoles) || shared.Method != model.GatekeepConditional {
		return nil
	}
	sendGatekeepReviewNotice(e, conditional, decision.FailedPublicRules)
	if conditional.AlertOnPrivateRuleFailure {
		return decision.FailedPrivateRules
	}
	return nil
}

func assignGatekeepPendingRole(e *events.GenericGuildMember, role snowflake.ID, roles []snowflake.ID) bool {
	if slices.Contains(roles, role) {
		return true
	}
	if err := e.Client().Rest.AddMemberRole(e.GuildID, e.Member.User.ID, role); err != nil {
		slog.Warn("failed to add pending role to user", "guild_id", e.GuildID, "user_id", e.Member.User.ID, "role_id", role, "error", err)
		return false
	}
	return true
}

func sendGatekeepReviewNotice(e *events.GenericGuildMember, policy model.ConditionalGatekeepSettings, failedRules []string) {
	var annotation string
	if policy.ShowFailedRules {
		annotation = gatekeep.FailedRuleAnnotation(failedRules)
	}
	if err := gatekeep.SendNotice(e.Client(), e.GuildID, e.Member, policy.Pending, annotation); err != nil {
		slog.Warn("failed to send Gatekeep review notice", "guild_id", e.GuildID, "user_id", e.Member.User.ID, "error", err)
	}
}

type gatekeepJoinMethod interface {
	decideJoin(discord.Member) gatekeepJoinDecision
}

type gatekeepJoinDecision struct {
	pendingRole snowflake.ID
	gatekeep.RuleDecision
}

func resolveGatekeepJoinMethod(shared model.GatekeepSettings, manual model.ManualGatekeepSettings, conditional model.ConditionalGatekeepSettings) (gatekeepJoinMethod, error) {
	switch shared.Method {
	case "", model.GatekeepManual:
		return manualGatekeep{pendingRole: shared.PendingRole, assignPending: manual.AddPendingRoleOnJoin}, nil
	case model.GatekeepConditional:
		return conditionalGatekeep{settings: shared, rules: conditional.Rules}, nil
	default:
		return nil, fmt.Errorf("unsupported Gatekeep method %q", shared.Method)
	}
}

type manualGatekeep struct {
	pendingRole   snowflake.ID
	assignPending bool
}

func (m manualGatekeep) decideJoin(discord.Member) gatekeepJoinDecision {
	if m.assignPending {
		return gatekeepJoinDecision{pendingRole: m.pendingRole}
	}
	return gatekeepJoinDecision{}
}

type conditionalGatekeep struct {
	settings model.GatekeepSettings
	rules    []model.GatekeepRule
}

func (m conditionalGatekeep) decideJoin(member discord.Member) gatekeepJoinDecision {
	if !m.settings.Enabled {
		return gatekeepJoinDecision{}
	}
	decision := gatekeepJoinDecision{pendingRole: m.settings.PendingRole}
	if !m.settings.HasDistinctRoles() {
		if m.settings.PendingRole == m.settings.ApprovedRole {
			decision.pendingRole = 0
		}
		decision.Errors = []error{fmt.Errorf("the Conditional Gatekeep method requires distinct pending and approved roles")}
		return decision
	}
	decision.RuleDecision = gatekeep.EvaluateRules(m.settings.GuildID, member, m.rules)
	return decision
}
