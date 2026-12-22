#!/bin/bash
# Makes the key the app list is signed with: once, or again to replace a
# lost or exposed one. The private half goes straight into the repository's
# APP_LIST_SIGNING_KEY secret and never touches the disk; the public half is
# written to internal/applist/key.pem, to commit and release (servers check
# each list with it, so they need that release before they take new ones).
#
# It's apart from the key releases are signed with, and can do much less:
# servers take only versions of apps they know from a list, from each app's
# own official address.
#
# With gh signed in (Git Bash on Windows works):
#   bash tools/applist/key.sh
set -euo pipefail
cd "$(dirname "$0")/../.."
key=$(openssl genpkey -algorithm ed25519)
printf '%s\n' "$key" | openssl pkey -pubout -out internal/applist/key.pem
printf '%s\n' "$key" | gh secret set APP_LIST_SIGNING_KEY -R zaimzamzuri/project-own
unset key
echo "The private key is in the repository's APP_LIST_SIGNING_KEY secret, and nowhere else."
echo "Commit internal/applist/key.pem; Project OWN checks app lists with it from the next release on."
