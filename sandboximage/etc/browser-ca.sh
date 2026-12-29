# Playwright's browsers trust the CA that the sandbox's TLS is inspected with
# (sourced; POSIX sh and bash). They do not read the system's bundle: Firefox
# takes a policy file, Chromium the home's NSS database. The CA can change when
# the sandbox starts.
export PLAYWRIGHT_FIREFOX_POLICIES_JSON="${PLAYWRIGHT_FIREFOX_POLICIES_JSON:-/etc/firefox/policies/policies.json}"
# Not $NODE_EXTRA_CA_CERTS: a project may name a CA of its own there.
iwato_ca=/run/openshell-supervisor-ca/material/ca.crt
# Chromium's database: the old place when it is there.
iwato_nss=${HOME:-}/.pki/nssdb
[ -d "$iwato_nss" ] || iwato_nss=${HOME:-}/.local/share/pki/nssdb
if [ -r "$iwato_ca" ] && ! cmp -s "$iwato_ca" "$iwato_nss/iwato-ca.pem"; then
  sh /etc/iwato/trust-browser-ca "$iwato_ca" "$iwato_nss" </dev/null >/dev/null 2>&1 || :
fi
unset iwato_ca iwato_nss
