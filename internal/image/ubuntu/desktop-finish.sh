#!/bin/sh
# Install Google Chrome on the Ubuntu desktop. adf runs this on the user's computer while it
# builds the template, never in the published image: Chrome's terms do not allow
# redistributing it. Safe to run again after a failure.
set -eu

export DEBIAN_FRONTEND=noninteractive
install -d -m 755 /etc/apt/keyrings
curl -fsSL https://dl.google.com/linux/linux_signing_key.pub | gpg --dearmor --yes -o /etc/apt/keyrings/google-chrome.gpg
arch="$(dpkg --print-architecture)"
echo "deb [arch=${arch} signed-by=/etc/apt/keyrings/google-chrome.gpg] https://dl.google.com/linux/chrome/deb/ stable main" \
  > /etc/apt/sources.list.d/google-chrome.list
apt-get update -qq
apt-get install -y -qq --no-install-recommends google-chrome-stable >/dev/null
apt-get clean
rm -rf /var/lib/apt/lists/*

# A blank start page and no first-run, sign-in, sync, default-browser, promotion, Privacy
# Sandbox, password or autofill prompts, matching the Debian desktop's Firefox policies.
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
  "HomepageLocation": "about:blank",
  "HomepageIsNewTabPage": false,
  "NewTabPageLocation": "about:blank",
  "RestoreOnStartup": 4,
  "RestoreOnStartupURLs": ["about:blank"]
}
EOF
echo "Google Chrome installed"
