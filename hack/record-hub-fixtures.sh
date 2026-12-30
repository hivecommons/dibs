#!/usr/bin/env bash
# Re-record the hub contract fixtures from a running hub.
#   HUB_URL=https://hub.example SESSION=<hive_hub_user cookie> hack/record-hub-fixtures.sh
# contract_test.go, main_test.go and the fakehub binary all depend on the
# fixture content. Output is pretty-printed JSON written to
# hack/fakehub/testdata/.
# whoami's personal fields (email, display_name, avatar_url) are rewritten to
# placeholders on the way in — TestFixtures_Anonymised enforces that — and the
# repos feed's keys are contract-limited, but review the whole diff for other
# identifying data (real owners, hive names) before committing. The contract
# test (go test ./hack/fakehub) then pins Dibs' clients to the new shape.
set -euo pipefail
: "${HUB_URL:?set HUB_URL}" "${SESSION:?set SESSION to a valid hive_hub_user cookie}"
out="$(cd "$(dirname "$0")" && pwd)/fakehub/testdata"
curl -fsS "$HUB_URL/api/saas/dibs/repos" | jq . > "$out/dibs-repos.json"
# -K - reads the header from stdin so the session cookie never appears in
# curl's argv (visible in ps on shared machines).
curl -fsS -K - "$HUB_URL/api/saas/whoami" <<EOF | jq '.email = "user@example.com" | .display_name = "Recorded User" | .avatar_url = "https://github.com/user.png"' > "$out/whoami.json"
header = "Cookie: hive_hub_user=$SESSION"
EOF
echo "recorded fixtures in $out"
