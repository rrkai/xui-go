#!/bin/sh
case $1 in
    amd64)
        ARCH="64"
        FNAME="amd64"
        ;;
    i386)
        ARCH="32"
        FNAME="i386"
        ;;
    armv8 | arm64 | aarch64)
        ARCH="arm64-v8a"
        FNAME="arm64"
        ;;
    armv7 | arm | arm32)
        ARCH="arm32-v7a"
        FNAME="arm"
        ;;
    *)
        ARCH="64"
        FNAME="amd64"
        ;;
esac
mkdir -p build/bin
# Fresh installs default to the latest Rust kernel from rrkai/Xray-core.
XRAY_RS_TAG=$(wget -q -O - "https://api.github.com/repos/rrkai/Xray-core/releases?per_page=30" | grep -o '"tag_name": *"Xray-Rs-v[^"]*"' | head -n 1 | sed 's/.*"\(Xray-Rs-v[^"]*\)".*/\1/')
if [ -z "$XRAY_RS_TAG" ]; then
    echo "获取 Rust 内核版本失败，请确认网络可以访问 GitHub" >&2
    exit 1
fi
cd build/bin
wget -q "https://github.com/rrkai/Xray-core/releases/download/${XRAY_RS_TAG}/Xray-linux-${ARCH}.zip" || exit 1
unzip -o "Xray-linux-${ARCH}.zip" xray || exit 1
rm -f "Xray-linux-${ARCH}.zip" geoip.dat geosite.dat LICENSE README.md
mv -f xray "xray-linux-${FNAME}"
chmod +x "xray-linux-${FNAME}"
wget -q "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat"
wget -q "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geosite.dat"
wget -q -O geoip_IR.dat https://github.com/chocolate4u/Iran-v2ray-rules/releases/latest/download/geoip.dat
wget -q -O geosite_IR.dat https://github.com/chocolate4u/Iran-v2ray-rules/releases/latest/download/geosite.dat
cd ../../
