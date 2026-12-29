# Playwright's browsers trust the CA that the sandbox's TLS is inspected with
# (sourced; POSIX sh and bash). They do not read the system's bundle: Firefox
# takes a policy file, Chromium the home's NSS database. The CA can change when
# the sandbox starts.
export PLAYWRIGHT_FIREFOX_POLICIES_JSON="${PLAYWRIGHT_FIREFOX_POLICIES_JSON:-/etc/firefox/policies/policies.json}"
if [ -r "${NODE_EXTRA_CA_CERTS:-}" ] && ! cmp -s "$NODE_EXTRA_CA_CERTS" "${HOME:-}/.pki/nssdb/iwato-ca.pem"; then
  sh /etc/iwato/trust-browser-ca "$NODE_EXTRA_CA_CERTS" </dev/null >/dev/null 2>&1 || :
fi
