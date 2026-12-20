# The adf Ubuntu desktop image: Ubuntu 26.04 with Xvfb, xfwm4, xfce4-panel, xdotool, scrot and
# fonts, provisioned by the same script adf uses when it builds the template locally.
# Google Chrome is not in this image: adf installs it on the user's computer
# (desktop-finish.sh), because Chrome may not be redistributed. So the image records
# /etc/adf-base-version, and adf writes /etc/adf-image-version once Chrome is in.
FROM ubuntu:26.04
COPY desktop-setup.sh /tmp/adf-setup.sh
RUN sh /tmp/adf-setup.sh && rm /tmp/adf-setup.sh
ARG ADF_IMAGE_VERSION
RUN test -n "$ADF_IMAGE_VERSION" && echo "$ADF_IMAGE_VERSION" > /etc/adf-base-version
