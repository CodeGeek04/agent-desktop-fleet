#!/bin/sh
# Install Google Chrome on the Ubuntu desktop. adf runs this on the user's computer while it
# builds the template, never in the published image: Chrome's terms do not allow
# redistributing it. Safe to run again after a failure.
set -eu

export DEBIAN_FRONTEND=noninteractive
install -d -m 755 /etc/apt/keyrings
# Download to a temp file first, so a failed or cut-off download never overwrites a good keyring.
key="$(mktemp)"
curl -fsSL -o "$key" https://dl.google.com/linux/linux_signing_key.pub
gpg --dearmor --yes -o /etc/apt/keyrings/google-chrome.gpg "$key"
rm -f "$key"
arch="$(dpkg --print-architecture)"
echo "deb [arch=${arch} signed-by=/etc/apt/keyrings/google-chrome.gpg] https://dl.google.com/linux/chrome/deb/ stable main" \
  > /etc/apt/sources.list.d/google-chrome.list
dpkg --configure -a >/dev/null
apt-get update -qq
apt-get install -y -qq --no-install-recommends google-chrome-stable >/dev/null
apt-get clean
rm -rf /var/lib/apt/lists/*

# Policies that cover the sign-in, sync, default-browser, promotion, Privacy Sandbox, password,
# autofill and search engine choice prompts, and set a blank start page, matching the Debian
# desktop's Firefox policies. (The first-run dialog is handled by the --no-first-run flag in
# desktop-start.sh.)
mkdir -p /etc/opt/chrome/policies/managed
cat > /etc/opt/chrome/policies/managed/adf.json <<'EOF'
{
  "BrowserSignin": 0,
  "SyncDisabled": true,
  "DefaultBrowserSettingEnabled": false,
  "PromotionalTabsEnabled": false,
  "PrivacySandboxPromptEnabled": false,
  "PasswordManagerEnabled": false,
  "AutofillAddressEnabled": false,
  "AutofillCreditCardEnabled": false,
  "MetricsReportingEnabled": false,
  "BackgroundModeEnabled": false,
  "BookmarkBarEnabled": false,
  "ShowHomeButton": false,
  "HomepageIsNewTabPage": false,
  "NewTabPageLocation": "about:blank",
  "RestoreOnStartup": 4,
  "RestoreOnStartupURLs": ["about:blank"],
  "DefaultSearchProviderEnabled": true,
  "DefaultSearchProviderName": "Google",
  "DefaultSearchProviderSearchURL": "https://www.google.com/search?q={searchTerms}"
}
EOF
echo "Google Chrome installed"
