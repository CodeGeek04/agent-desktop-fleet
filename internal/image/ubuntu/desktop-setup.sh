#!/bin/sh
# Provision the Ubuntu agent desktop. Runs once per template: in the image build, or on the
# user's computer when adf builds the template from ubuntu:26.04.
# Stack: Xvfb (virtual X display), xfwm4 (window manager), xfce4-panel (taskbar), xdotool
# (input), scrot (screenshots) and the same fonts as the Debian desktop. Google Chrome is not
# installed here: desktop-finish.sh installs it on the user's computer, because Chrome may not
# be redistributed in a published image. curl and gpg are for that step.
set -eu

export DEBIAN_FRONTEND=noninteractive
dpkg --configure -a >/dev/null
apt-get update -qq
apt-get install -y -qq --no-install-recommends \
  xvfb xfwm4 xfce4-panel xdotool scrot \
  dbus-x11 x11-xserver-utils ca-certificates procps curl gpg \
  fonts-dejavu-core fonts-noto-core fonts-wqy-microhei fonts-noto-color-emoji \
  >/dev/null
apt-get clean
rm -rf /var/lib/apt/lists/*

# Chrome runs as this normal user, so its sandbox works without --no-sandbox (which would put
# a warning bar in every screenshot).
id adf >/dev/null 2>&1 || useradd --create-home --shell /bin/bash adf

# One top panel with the window list and a clock. Writing the panel's settings up front also
# stops it from asking "default config or one empty panel" on its first start.
conf=/home/adf/.config/xfce4/xfconf/xfce-perchannel-xml
mkdir -p "$conf"
cat > "$conf/xfce4-panel.xml" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<channel name="xfce4-panel" version="1.0">
  <property name="configver" type="int" value="2"/>
  <property name="panels" type="array">
    <value type="int" value="1"/>
    <property name="panel-1" type="empty">
      <property name="position" type="string" value="p=6;x=0;y=0"/>
      <property name="length" type="uint" value="100"/>
      <property name="position-locked" type="bool" value="true"/>
      <property name="size" type="uint" value="30"/>
      <property name="plugin-ids" type="array">
        <value type="int" value="1"/>
        <value type="int" value="2"/>
        <value type="int" value="3"/>
      </property>
    </property>
  </property>
  <property name="plugins" type="empty">
    <property name="plugin-1" type="string" value="tasklist"/>
    <property name="plugin-2" type="string" value="separator">
      <property name="expand" type="bool" value="true"/>
      <property name="style" type="uint" value="0"/>
    </property>
    <property name="plugin-3" type="string" value="clock"/>
  </property>
</channel>
EOF
chown -R adf:adf /home/adf/.config

# Which catalog entry this is. adf reads it after restoring a saved copy, because smolvm
# checkpoints do not keep labels.
echo ubuntu > /etc/adf-os
echo "desktop packages installed"
