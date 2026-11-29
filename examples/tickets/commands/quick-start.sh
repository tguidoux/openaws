#!/usr/bin/env bash
# OpenTickets quick start: a full workflow over the AWS JSON 1.1 API with curl's SigV4 signer.
#
#   export AWS_ENDPOINT_URL=http://localhost:9350 AWS_DEFAULT_REGION=us-east-1
#   export AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=...
#   examples/tickets/commands/quick-start.sh
#
# Requires curl 7.75+ and jq.
set -euo pipefail

: "${AWS_ENDPOINT_URL:=http://localhost:9350}"
: "${AWS_DEFAULT_REGION:=us-east-1}"
: "${AWS_ACCESS_KEY_ID:?set AWS_ACCESS_KEY_ID}"
: "${AWS_SECRET_ACCESS_KEY:?set AWS_SECRET_ACCESS_KEY}"

# ot <Action> <json> — call an OpenTickets action and print the JSON response.
ot() {
  curl -sS --fail-with-body "$AWS_ENDPOINT_URL/" \
    --aws-sigv4 "aws:amz:$AWS_DEFAULT_REGION:tickets" \
    --user "$AWS_ACCESS_KEY_ID:$AWS_SECRET_ACCESS_KEY" \
    -H 'Content-Type: application/x-amz-json-1.1' \
    -H "X-Amz-Target: OpenTickets.$1" \
    -d "$2"
}

suffix=$RANDOM
ws=$(ot CreateWorkspace "{\"Name\":\"Demo $suffix\",\"UrlKey\":\"demo-$suffix\",\"ClientToken\":\"demo-$suffix\"}" | jq -r .Workspace.WorkspaceId)
echo "workspace: $ws"

me=$(ot CreateMember "{\"WorkspaceId\":\"$ws\",\"Email\":\"me-$suffix@example.com\",\"DisplayName\":\"Me\",\"Role\":\"ADMIN\",\"Principal\":\"$AWS_ACCESS_KEY_ID\"}" | jq -r .Member.MemberId)
team=$(ot CreateTeam "{\"WorkspaceId\":\"$ws\",\"Key\":\"DEMO\",\"Name\":\"Demo team\"}" | jq -r .Team.TeamId)
bug=$(ot CreateLabel "{\"WorkspaceId\":\"$ws\",\"Name\":\"Bug\",\"Color\":\"#eb5757\"}" | jq -r .Label.LabelId)
project=$(ot CreateProject "{\"WorkspaceId\":\"$ws\",\"Name\":\"Launch\",\"State\":\"STARTED\",\"LeadId\":\"$me\",\"TeamIds\":[\"$team\"]}" | jq -r .Project.ProjectId)
start=$(date +%s)
cycle=$(ot CreateCycle "{\"TeamId\":\"$team\",\"Name\":\"Sprint 1\",\"StartsAt\":$start,\"EndsAt\":$((start + 14 * 86400))}" | jq -r .Cycle.CycleId)

ot CreateIssue "{\"TeamId\":\"$team\",\"Title\":\"Login fails with SSO\",\"Priority\":\"URGENT\",\"AssigneeId\":\"$me\",\"LabelIds\":[\"$bug\"],\"ProjectId\":\"$project\",\"CycleId\":\"$cycle\"}" | jq -r '.Issue | "created \(.Identifier) (\(.Arn))"'
ot CreateIssue "{\"TeamId\":\"$team\",\"Title\":\"Write SAML docs\",\"ParentId\":\"DEMO-1\",\"Estimate\":2}" | jq -r '.Issue | "created sub-issue \(.Identifier)"'
ot CreateIssue "{\"TeamId\":\"$team\",\"Title\":\"Release notes\",\"DueDate\":\"2030-01-31\"}" | jq -r '.Issue | "created \(.Identifier)"'

ot CreateIssueRelation '{"IssueId":"DEMO-1","RelatedIssueId":"DEMO-3","Type":"BLOCKS"}' >/dev/null
ot CreateComment '{"IssueId":"DEMO-1","Body":"Reproduced on staging."}' >/dev/null

started=$(ot ListWorkflowStates "{\"TeamId\":\"$team\"}" | jq -r '.WorkflowStates[] | select(.Type=="STARTED") | .StateId' | head -1)
ot UpdateIssue "{\"IssueId\":\"DEMO-1\",\"StateId\":\"$started\"}" | jq -r '.Issue | "\(.Identifier) is now \(.StateType)"'

echo "urgent and high priority issues:"
ot ListIssues "{\"WorkspaceId\":\"$ws\",\"Filter\":{\"Priorities\":[\"URGENT\",\"HIGH\"]},\"SortBy\":\"PRIORITY\"}" | jq -r '.Issues[] | "  \(.Identifier)  \(.Title)"'

echo "activity of DEMO-1:"
ot ListIssueEvents '{"IssueId":"DEMO-1"}' | jq -r '.Events[] | "  \(.Type) \(.Field // "")"'

ot TagResource "{\"ResourceArn\":$(ot GetIssue '{"IssueId":"DEMO-1"}' | jq .Issue.Arn),\"Tags\":[{\"Key\":\"customer\",\"Value\":\"acme\"}]}" >/dev/null
ot GetProject "{\"ProjectId\":\"$project\"}" | jq -r '.Project | "project \(.Name): \(.Progress.Completed)/\(.Progress.Total) done"'
echo "open the UI at http://localhost:9351/w/demo-$suffix"
