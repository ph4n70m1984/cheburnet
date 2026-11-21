include $(TOPDIR)/rules.mk

PKG_NAME:=cheburnet
PKG_VERSION:=0.1.0-xray
PKG_RELEASE:=1

PKG_BUILD_DIR:=$(BUILD_DIR)/$(PKG_NAME)-$(PKG_VERSION)

include $(INCLUDE_DIR)/package.mk

define Package/cheburnet
  SECTION:=net
  CATEGORY:=Network
  TITLE:=Chebur.NET Transparent Proxy Routing Daemon
  DEPENDS:=+nftables +kmod-nft-tproxy +ip-full +ca-bundle +unzip
  URL:=https://github.com/ph4n70m1984/cheburnet
endef

define Package/cheburnet/description
  Transparent proxying daemon for OpenWrt powered by Xray-core,
  supporting VLESS (Reality/XHTTP/WS/gRPC), VMess, Trojan, Shadowsocks, and Hysteria2.
endef

define Build/Compile
	# Бинарник компилируется Go хостом заранее
endef

define Package/cheburnet/install
	$(INSTALL_DIR) $(1)/usr/bin
	$(INSTALL_BIN) $(PKG_BUILD_DIR)/cheburnetd $(1)/usr/bin/cheburnetd

	$(INSTALL_DIR) $(1)/etc/config
	$(INSTALL_CONF) ./files/etc/config/cheburnet $(1)/etc/config/cheburnet

	$(INSTALL_DIR) $(1)/etc/init.d
	$(INSTALL_BIN) ./files/etc/init.d/cheburnet $(1)/etc/init.d/cheburnet

	$(INSTALL_DIR) $(1)/usr/share/luci/menu.d
	$(INSTALL_DATA) ./files/usr/share/luci/menu.d/luci-app-cheburnet.json $(1)/usr/share/luci/menu.d/luci-app-cheburnet.json

	$(INSTALL_DIR) $(1)/usr/share/rpcd/acl.d
	$(INSTALL_DATA) ./files/usr/share/rpcd/acl.d/luci-app-cheburnet.json $(1)/usr/share/rpcd/acl.d/luci-app-cheburnet.json

	$(INSTALL_DIR) $(1)/www/luci-static/resources/view/cheburnet/modules
	$(INSTALL_DATA) ./files/www/luci-static/resources/view/cheburnet/dashboard.js $(1)/www/luci-static/resources/view/cheburnet/dashboard.js
	$(INSTALL_DATA) ./files/www/luci-static/resources/view/cheburnet/modules/*.js $(1)/www/luci-static/resources/view/cheburnet/modules/
endef

$(eval $(call BuildPackage,cheburnet))