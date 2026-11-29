package main

import (
	"context"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// seedStartupWorkspaces creates the workspaces listed in tickets.startup with
// their members and teams. A workspace whose URL key already exists (e.g.
// persistent storage after a restart) is skipped.
func seedStartupWorkspaces(engine *tickets.Engine, seeds []StartupWorkspace, log logger.LoggerInterface) error {
	ctx := context.Background()
	for _, seed := range seeds {
		out, err := engine.CreateWorkspace(ctx, &tickets.CreateWorkspaceInput{Name: seed.Name, UrlKey: seed.UrlKey})
		if types.IsCode(err, types.ErrConflict) {
			log.Infof("startup workspace %q already exists", seed.Name)
			continue
		}
		if err != nil {
			return err
		}
		wsID := out.Workspace.WorkspaceId
		var memberIDs []string
		for _, m := range seed.Members {
			mo, err := engine.CreateMember(ctx, &tickets.CreateMemberInput{
				WorkspaceId: wsID, Email: m.Email, DisplayName: m.DisplayName, Role: m.Role, Principal: m.Principal,
			})
			if err != nil {
				return err
			}
			memberIDs = append(memberIDs, mo.Member.MemberId)
		}
		for _, t := range seed.Teams {
			if _, err := engine.CreateTeam(ctx, &tickets.CreateTeamInput{WorkspaceId: wsID, Key: t.Key, Name: t.Name, MemberIds: memberIDs}); err != nil {
				return err
			}
		}
		log.Infof("created startup workspace %q (%s): %d members, %d teams", seed.Name, wsID, len(seed.Members), len(seed.Teams))
	}
	return nil
}
