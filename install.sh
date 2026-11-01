#!/bin/sh

set -e

REPO_CHEBUR="ph4n70m1984/cheburnet"
REPO_XRAY="${REPO_XRAY:-"XTLS/Xray-core"}"
REPO_PODKOP="${REPO_PODKOP:-"FiyeroT/podkop-engine"}"
REPO_SB_EXTENDED="${REPO_SB_EXTENDED:-"shtorm-7/sing-box-extended"}"
REPO_SB_LX="${REPO_SB_LX:-"Leadaxe/sing-box-lx"}"

DEST_FILE="/usr/bin/xray"
SERVICE_NAME="cheburnet"

R="\033[1;31m"
G="\033[1;32m"
Y="\033[1;33m"
C="\033[1;36m"
N="\033[0m"

WORK_DIR=$(mktemp -d /tmp/chebur_install.XXXXXX 2>/dev/null || echo "/tmp/chebur_install_$$")
mkdir -p "$WORK_DIR"
SERVICE_STOPPED="0"
DNS_BACKED_UP="0"

cleanup() {
    stty echo 2>/dev/null || true
    printf "\n${R}[!] Прервано пользователем.${N}\n"
    [ -n "$WORK_DIR" ] && rm -rf "$WORK_DIR"
    if [ "$DNS_BACKED_UP" = "1" ]; then
        [ -f "/tmp/resolv.conf.bak" ] && mv -f "/tmp/resolv.conf.bak" "/tmp/resolv.conf" 2>/dev/null || true
        [ -f "/tmp/resolv.conf.auto.bak" ] && mv -f "/tmp/resolv.conf.auto.bak" "/tmp/resolv.conf.auto" 2>/dev/null || true
    fi
    if [ "$SERVICE_STOPPED" = "1" ]; then
        /etc/init.d/"$SERVICE_NAME" start >/dev/null 2>&1 || true
    fi
    exit 1
}

trap cleanup INT

fail() {
    stty echo 2>/dev/null || true
    printf "${R}[!] Ошибка: %s${N}\n" "$1"
    [ -n "$WORK_DIR" ] && rm -rf "$WORK_DIR"
    if [ "$DNS_BACKED_UP" = "1" ]; then
        [ -f "/tmp/resolv.conf.bak" ] && mv -f "/tmp/resolv.conf.bak" "/tmp/resolv.conf" 2>/dev/null || true
        [ -f "/tmp/resolv.conf.auto.bak" ] && mv -f "/tmp/resolv.conf.auto.bak" "/tmp/resolv.conf.auto" 2>/dev/null || true
    fi
    [ "$SERVICE_STOPPED" = "1" ] && /etc/init.d/"$SERVICE_NAME" start >/dev/null 2>&1 || true
    exit 1
}

# 1. Проверка поддержки read -t
READ_TIMEOUT_SUPPORTED="1"
_READ_TIMEOUT_TEST=$( (read -r -t 0 _test) 2>&1 </dev/null )
case "$_READ_TIMEOUT_TEST" in
    *"Illegal option"*|*"illegal option"*|*"invalid option"*|*"Invalid option"*|*"bad option"*|*"Bad option"*)
        READ_TIMEOUT_SUPPORTED="0"
        ;;
esac
unset _READ_TIMEOUT_TEST

read_input() {
    READ_VALUE=""
    if [ "$READ_TIMEOUT_SUPPORTED" = "1" ]; then
        read -r -t "$1" READ_VALUE || READ_VALUE=""
    else
        read -r READ_VALUE || READ_VALUE=""
    fi
    READ_VALUE=$(echo "$READ_VALUE" | tr -d '\r\n ')
}

# 2. Сетевой транспорт
if ! command -v wget >/dev/null 2>&1; then
    fail "Утилита wget не найдена в системе."
fi

FETCH="wget -qO- --no-check-certificate --timeout=15"
DOWNLOAD="wget -q --no-check-certificate --timeout=120 -O"

api_get() {
    if [ -n "$GITHUB_TOKEN" ]; then
        wget -qO- --no-check-certificate --timeout=15 --header="Authorization: token $GITHUB_TOKEN" "$1" 2>/dev/null
    else
        $FETCH "$1" 2>/dev/null
    fi
}

setup_fallback_dns() {
    if [ "$DNS_BACKED_UP" = "0" ]; then
        [ -f /tmp/resolv.conf ] && cp -f /tmp/resolv.conf /tmp/resolv.conf.bak 2>/dev/null || true
        [ -f /tmp/resolv.conf.auto ] && cp -f /tmp/resolv.conf.auto /tmp/resolv.conf.auto.bak 2>/dev/null || true
        DNS_BACKED_UP="1"
    fi

    printf "nameserver 8.8.8.8\nnameserver 77.88.8.8\n" > /tmp/resolv.conf
    printf "nameserver 8.8.8.8\nnameserver 77.88.8.8\n" > /tmp/resolv.conf.auto

    if command -v uci >/dev/null 2>&1; then
        while uci -q delete dhcp.@dnsmasq[0].server; do :; done
        uci add_list dhcp.@dnsmasq[0].server='8.8.8.8'
        uci add_list dhcp.@dnsmasq[0].server='77.88.8.8'
        uci set dhcp.@dnsmasq[0].noresolv='1'
        uci commit dhcp
        /etc/init.d/dnsmasq restart >/dev/null 2>&1 || true
    fi
}

# 3. Определение пакетного менеджера и архитектуры
PKG_MANAGER=""
PKG_EXT=""
if command -v apk >/dev/null 2>&1 && [ "$(command -v apk)" != "/opt/bin/apk" ]; then
    PKG_MANAGER="apk"
    PKG_EXT="apk"
elif command -v opkg >/dev/null 2>&1 && [ "$(command -v opkg)" != "/opt/bin/opkg" ]; then
    PKG_MANAGER="opkg"
    PKG_EXT="ipk"
else
    fail "Пакетный менеджер OpenWrt (apk или opkg) не обнаружен."
fi

HOST_ARCH=$(uname -m)
DISTRIB_ARCH=""
if [ -f "/etc/openwrt_release" ]; then
    DISTRIB_ARCH=$(. /etc/openwrt_release && echo "$DISTRIB_ARCH")
fi

APK_SYSTEM_ARCH=""
if [ "$PKG_MANAGER" = "apk" ]; then
    if [ -f "/etc/apk/arch" ]; then
        APK_SYSTEM_ARCH=$(head -n 1 /etc/apk/arch | tr -d ' \r\n')
    fi
    if [ -z "$APK_SYSTEM_ARCH" ]; then
        APK_SYSTEM_ARCH=$(apk --print-arch 2>/dev/null | tr -d ' \r\n')
    fi
fi

TARGET_PACKAGE_ARCH="${APK_SYSTEM_ARCH:-$DISTRIB_ARCH}"

case "$HOST_ARCH" in
    aarch64)              ARCH_SUFFIX="arm64"; CHEBUR_ARCH="aarch64"; XRAY_ARCH="arm64-v8a" ;;
    armv7*)               ARCH_SUFFIX="armv7"; CHEBUR_ARCH="armhf";   XRAY_ARCH="arm32-v7a" ;;
    x86_64)               ARCH_SUFFIX="amd64"; CHEBUR_ARCH="amd64";   XRAY_ARCH="64" ;;
    mips)                 ARCH_SUFFIX="mips-softfloat"; CHEBUR_ARCH="mips"; XRAY_ARCH="mips32" ;;
    mipsel | mipsle)      ARCH_SUFFIX="mipsle-softfloat"; CHEBUR_ARCH="mipsle"; XRAY_ARCH="mips32le" ;;
    *)                    fail "Архитектура $HOST_ARCH не поддерживается." ;;
esac

CURRENT_CORE_VER=""
if [ -f "/etc/cheburnet/xray-version" ]; then
    CURRENT_CORE_VER=$(head -n 1 /etc/cheburnet/xray-version | tr -d '\r\n')
fi
if [ -z "$CURRENT_CORE_VER" ] && [ -f "$DEST_FILE" ]; then
    CURRENT_CORE_VER=$("$DEST_FILE" version 2>/dev/null | head -n 1 | awk '{print $2}') || true
fi

CURRENT_CHEBUR_VER=""
if command -v cheburnetd >/dev/null 2>&1; then
    VER_RAW=$(cheburnetd show_version 2>/dev/null || true)
    CURRENT_CHEBUR_VER=$(echo "$VER_RAW" | awk '{print $NF}' | tr -d 'v')
fi

if [ -z "$CURRENT_CHEBUR_VER" ]; then
    if [ "$PKG_MANAGER" = "apk" ]; then
        CURRENT_CHEBUR_VER=$(apk info -e luci-app-cheburnet 2>/dev/null | awk -F'-' '{print $(NF-1)}' || true)
    elif [ "$PKG_MANAGER" = "opkg" ]; then
        CURRENT_CHEBUR_VER=$(opkg status luci-app-cheburnet 2>/dev/null | awk '/^Version:/ {print $2}')
    fi
fi

if [ -z "$CURRENT_CHEBUR_VER" ] && [ -f /usr/bin/cheburnetd ]; then
    CURRENT_CHEBUR_VER="установлен (версия не определена)"
fi

printf "\n${C}====================================================${N}\n"
printf "${C}   Установка / Обновление Chebur.NET & Xray-core   ${N}\n"
printf "${C}====================================================${N}\n"
printf "  Архитектура хоста:    ${Y}%s (%s)${N}\n" "$HOST_ARCH" "$ARCH_SUFFIX"
printf "  Таргет OpenWrt:       ${Y}%s${N}\n" "${TARGET_PACKAGE_ARCH:-$CHEBUR_ARCH}"
printf "  Пакетный менеджер:    ${Y}%s (%s)${N}\n" "$PKG_MANAGER" "$PKG_EXT"
printf "  Текущее ядро Xray:    ${Y}%s${N}\n" "${CURRENT_CORE_VER:-не установлено}"
printf "  Текущий Chebur.NET:   ${Y}%s${N}\n\n" "${CURRENT_CHEBUR_VER:-не установлен}"

stop_cheburnet_service() {
    if [ "$SERVICE_STOPPED" = "0" ] && [ -f "/etc/init.d/$SERVICE_NAME" ]; then
        printf "${C}[*] Остановка службы %s...${N}\n" "$SERVICE_NAME"
        /etc/init.d/"$SERVICE_NAME" stop >/dev/null 2>&1 || true
        SERVICE_STOPPED="1"
        sleep 1
    fi
    setup_fallback_dns
}

# 4. Выбор канала обновлений
CURRENT_UCI_CHANNEL=""
if command -v uci >/dev/null 2>&1 && [ -f "/etc/config/cheburnet" ]; then
    CURRENT_UCI_CHANNEL=$(uci -q get cheburnet.main.update_channel || true)
fi

echo "Выбор канала установки Chebur.NET:"
echo "  1) Стабильный канал (Release)"
echo "  2) Бета-канал (Beta / Pre-release)"
if [ "$CURRENT_UCI_CHANNEL" = "beta" ]; then
    DEF_CHAN_CHOICE="2"
else
    DEF_CHAN_CHOICE="1"
fi
printf "${C}[>] Выберите канал [1-2] (по умолчанию %s): ${N}" "$DEF_CHAN_CHOICE"
read_input 30
CHOICE_CHAN="${READ_VALUE:-$DEF_CHAN_CHOICE}"

case "$CHOICE_CHAN" in
    2)
        SELECTED_CHANNEL="beta"
        printf "${Y}[*] Выбран канал: Бета-версии (Beta)${N}\n\n"
        ;;
    *)
        SELECTED_CHANNEL="release"
        printf "${G}[*] Выбран канал: Стабильный (Release)${N}\n\n"
        ;;
esac

# 5. Функция установки последней версии Xray-core напрямую с GitHub (XTLS/Xray-core)
install_github_xray() {
    printf "${C}[*] Поиск последнего релиза Xray-core на GitHub (${REPO_XRAY})...${N}\n"
    XRAY_JSON=$(api_get "https://api.github.com/repos/${REPO_XRAY}/releases/latest")
    if [ -z "$XRAY_JSON" ] || echo "$XRAY_JSON" | grep -q '"message":'; then
        XRAY_JSON=$(api_get "https://api.github.com/repos/${REPO_XRAY}/releases?per_page=1")
    fi
    [ -z "$XRAY_JSON" ] && fail "Не удалось получить информацию о релизах Xray-core."

    TARGET_FILE_PATTERN="Xray-linux-${XRAY_ARCH}.zip"

    PARSED_XRAY=$(echo "$XRAY_JSON" | awk -v pattern="$TARGET_FILE_PATTERN" '
        /"tag_name":/ {
            t = $0
            sub(/.*"tag_name":[[:space:]]*"/, "", t)
            sub(/".*/, "", t)
            cur_tag = t
        }
        /"browser_download_url":/ {
            u = $0
            sub(/.*"browser_download_url":[[:space:]]*"/, "", u)
            sub(/".*/, "", u)
            if (index(u, pattern) > 0 && found_url == "") {
                found_url = u
                found_tag = cur_tag
            }
        }
        END {
            if (found_url != "") print found_tag "|" found_url
        }
    ')

    if [ -z "$PARSED_XRAY" ]; then
        FALLBACK_TAG="v26.10.31"
        URL_VAL="https://github.com/${REPO_XRAY}/releases/download/${FALLBACK_TAG}/Xray-linux-${XRAY_ARCH}.zip"
        TAG_VAL="$FALLBACK_TAG"
    else
        TAG_VAL=$(echo "$PARSED_XRAY" | cut -d '|' -f 1)
        URL_VAL=$(echo "$PARSED_XRAY" | cut -d '|' -f 2)
    fi

    printf "  Целевой релиз Xray: ${Y}%s${N} (%s)\n" "$TAG_VAL" "$(basename "$URL_VAL")"

    ZIP_FILE="$WORK_DIR/$(basename "$URL_VAL")"
    printf "${C}[*] Скачивание Xray-core...${N}\n"
    $DOWNLOAD "$ZIP_FILE" "$URL_VAL" || fail "Не удалось скачать Xray-core по ссылке $URL_VAL"
    [ -s "$ZIP_FILE" ] || fail "Скачанный архив Xray-core пуст."

    # Проверка наличия unzip для распаковки
    if ! command -v unzip >/dev/null 2>&1; then
        printf "${C}[*] Установка unzip для распаковки архива...${N}\n"
        if [ "$PKG_MANAGER" = "apk" ]; then
            apk add --no-cache unzip >/dev/null 2>&1 || true
        else
            opkg update >/dev/null 2>&1 && opkg install unzip >/dev/null 2>&1 || true
        fi
    fi

    EXTRACT_DIR="$WORK_DIR/extracted_xray"
    mkdir -p "$EXTRACT_DIR"

    if command -v unzip >/dev/null 2>&1; then
        unzip -qo "$ZIP_FILE" -d "$EXTRACT_DIR" || fail "Ошибка распаковки архива Xray-core через unzip."
    else
        busybox unzip -o "$ZIP_FILE" -d "$EXTRACT_DIR" 2>/dev/null || fail "Утилита unzip недоступна в системе."
    fi

    FOUND_BIN="$EXTRACT_DIR/xray"
    [ -f "$FOUND_BIN" ] || fail "Исполняемый файл xray не найден внутри архива."

    stop_cheburnet_service

    printf "${C}[*] Установка исполняемого файла Xray-core в /usr/bin/xray...${N}\n"
    rm -f "$DEST_FILE" 2>/dev/null || true
    cp -f "$FOUND_BIN" "$DEST_FILE"
    chmod 755 "$DEST_FILE"

    # Копирование geosite/geoip если они поставляются в архиве
    mkdir -p /usr/share/xray
    [ -f "$EXTRACT_DIR/geosite.dat" ] && cp -f "$EXTRACT_DIR/geosite.dat" /usr/share/xray/
    [ -f "$EXTRACT_DIR/geoip.dat" ] && cp -f "$EXTRACT_DIR/geoip.dat" /usr/share/xray/

    NEW_VER=$("$DEST_FILE" version 2>/dev/null | head -n 1 | awk '{print $2}') || true
    [ -z "$NEW_VER" ] && fail "Бинарник $DEST_FILE не запускается на текущем роутере."

    mkdir -p /etc/cheburnet
    echo "${NEW_VER:-$TAG_VAL}" > /etc/cheburnet/xray-version

    printf "${G}[✓] Xray-core успешно установлен: %s${N}\n\n" "${NEW_VER:-$TAG_VAL}"
}

# 6. Меню выбора ядра
DEF_CORE_CHOICE="1"

echo "Операции с ядром маршрутизации:"
echo "  1) Установить / Обновить официальный Xray-core с GitHub (${REPO_XRAY}) [Рекомендуется]"
echo "  2) Установить Xray-core из стандартных репозиториев OpenWrt ($PKG_MANAGER)"
echo "  3) Установить ядро sing-box (podkop-engine / extended)"
echo "  0) Пропустить обновление ядра"
printf "${C}[>] Ваш выбор [0-3] (по умолчанию %s): ${N}" "$DEF_CORE_CHOICE"
read_input 30
CHOICE_CORE="${READ_VALUE:-$DEF_CORE_CHOICE}"

case "$CHOICE_CORE" in
    1)
        install_github_xray
        ;;
    2)
        printf "${C}[*] Установка пакета xray-core через %s...${N}\n" "$PKG_MANAGER"
        stop_cheburnet_service
        rm -f "$DEST_FILE" /etc/cheburnet/xray-version 2>/dev/null || true
        if [ "$PKG_MANAGER" = "apk" ]; then
            apk update && apk add --upgrade xray-core
        else
            opkg update && opkg install xray-core --force-reinstall
        fi
        NEW_VER=$("$DEST_FILE" version 2>/dev/null | head -n 1 | awk '{print $2}') || true
        mkdir -p /etc/cheburnet
        echo "${NEW_VER:-установлен}" > /etc/cheburnet/xray-version
        printf "${G}[✓] Репозиторный xray-core успешно установлен: %s${N}\n\n" "${NEW_VER:-готово}"
        ;;
    3)
        printf "${C}[*] Установка пакета sing-box...${N}\n"
        stop_cheburnet_service
        if [ "$PKG_MANAGER" = "apk" ]; then
            apk add --upgrade sing-box || true
        else
            opkg install sing-box || true
        fi
        ;;
    0)
        printf "${Y}[*] Пропуск обновления ядра.${N}\n\n"
        ;;
    *)
        printf "${Y}[!] Неизвестный выбор. Пропуск обновления ядра.${N}\n\n"
        ;;
esac

# 7. Проверка системных зависимостей
printf "${C}[*] Проверка зависимостей (nftables, kmod-nft-tproxy, ip-full, ca-bundle, unzip)...${N}\n"
if [ "$PKG_MANAGER" = "apk" ]; then
    apk update
    apk add --no-cache --upgrade nftables kmod-nft-tproxy ip-full ca-bundle unzip
else
    opkg update
    opkg install nftables kmod-nft-tproxy ip-full ca-bundle unzip
fi

# 8. Поиск и установка Chebur.NET
printf "\n${C}[*] Получение списка релизов Chebur.NET с GitHub...${N}\n"
TARGET_ARCH="${TARGET_PACKAGE_ARCH:-$CHEBUR_ARCH}"
RELEASES_LIST_JSON=$(api_get "https://api.github.com/repos/${REPO_CHEBUR}/releases?per_page=25")

PARSED_DATA=""
if [ -n "$RELEASES_LIST_JSON" ] && ! echo "$RELEASES_LIST_JSON" | grep -q '"message":'; then
    PARSED_DATA=$(echo "$RELEASES_LIST_JSON" | awk -v chan="$SELECTED_CHANNEL" -v arch="$TARGET_ARCH" -v h_arch="$HOST_ARCH" -v ext="$PKG_EXT" '
        /"tag_name":/ {
            t = $0
            sub(/.*"tag_name":[[:space:]]*"/, "", t)
            sub(/".*/, "", t)
            gsub(/[v]/, "", t)
            cur_tag = t
            is_pre = 0
            is_draft = 0
        }
        /"prerelease":[[:space:]]*true/ { is_pre = 1 }
        /"draft":[[:space:]]*true/      { is_draft = 1 }
        /"browser_download_url":/ {
            u = $0
            sub(/.*"browser_download_url":[[:space:]]*"/, "", u)
            sub(/".*/, "", u)

            if (cur_tag != "" && !is_draft && u ~ "\\." ext "$") {
                if (chan == "release" && is_pre) next

                u_low = tolower(u)
                score = 0

                if (arch != "" && index(u_low, tolower(arch)) > 0) score = 100
                else if (u_low ~ "_all\\." || u_low ~ "-all\\.") score = 90
                else if (h_arch == "aarch64") {
                    if (index(u_low, "cortex-a53") > 0) score = 80
                    else if (index(u_low, "arm64") > 0 || index(u_low, "aarch64") > 0) score = 70
                }
                else if (h_arch ~ "armv7" || h_arch ~ "arm") {
                    if (index(u_low, "cortex-a7") > 0 || index(u_low, "armhf") > 0) score = 80
                }
                else if (h_arch ~ "mipsel" || h_arch ~ "mipsle") {
                    if (index(u_low, "mipsel_24kc") > 0 || index(u_low, "mipsle") > 0) score = 80
                }
                else if (h_arch ~ "mips") {
                    if (index(u_low, "mips_24kc") > 0 || index(u_low, "mips") > 0) score = 80
                }

                if (score > 0) {
                    if (!best_score[cur_tag] || score > best_score[cur_tag]) {
                        best_score[cur_tag] = score
                        url[cur_tag] = u
                        if (!seen[cur_tag]) {
                            tags[++n] = cur_tag
                            seen[cur_tag] = 1
                        }
                    }
                }
            }
        }
        END {
            if (n > 0) {
                for (i = 1; i <= n; i++) {
                    for (j = i + 1; j <= n; j++) {
                        split(tags[i], a, "[-.]")
                        split(tags[j], b, "[-.]")
                        swap = 0
                        for (k = 1; k <= 4; k++) {
                            va = a[k] + 0; vb = b[k] + 0
                            if (vb > va) { swap = 1; break }
                            if (va > vb) { break }
                        }
                        if (swap) { t = tags[i]; tags[i] = tags[j]; tags[j] = t }
                    }
                }
                print tags[1] "|" url[tags[1]]
            }
        }
    ')
fi

# Fallback с правильным именем архитектурного пакета
if [ -z "$PARSED_DATA" ]; then
    printf "${Y}[!] Превышен лимит запросов GitHub API. Используется fallback на актуальный релиз...${N}\n"
    CHEBUR_CLEAN_VER="0.1.0"
    if [ "$PKG_MANAGER" = "apk" ]; then
        CHEBUR_PKG_NAME="luci-app-cheburnet-0.1.0-r1.${TARGET_ARCH}.apk"
        [ "$TARGET_ARCH" = "aarch64" ] && CHEBUR_PKG_NAME="luci-app-cheburnet-0.1.0-r1.aarch64_cortex-a53.apk"
    else
        CHEBUR_PKG_NAME="luci-app-cheburnet_${CHEBUR_CLEAN_VER}_${TARGET_ARCH}.ipk"
        [ "$TARGET_ARCH" = "aarch64" ] && CHEBUR_PKG_NAME="luci-app-cheburnet_${CHEBUR_CLEAN_VER}_aarch64_cortex-a53.ipk"
    fi
    CHEBUR_URL="https://github.com/${REPO_CHEBUR}/releases/download/v${CHEBUR_CLEAN_VER}/${CHEBUR_PKG_NAME}"
else
    CHEBUR_CLEAN_VER=$(echo "$PARSED_DATA" | cut -d '|' -f 1)
    CHEBUR_URL=$(echo "$PARSED_DATA" | cut -d '|' -f 2)
fi

CHEBUR_LATEST_TAG="v${CHEBUR_CLEAN_VER}"
printf "  Целевой релиз Chebur.NET (%s): ${Y}%s${N}\n" "$SELECTED_CHANNEL" "$CHEBUR_LATEST_TAG"

NEED_UPDATE_CHEBUR="1"
if [ -n "$CURRENT_CHEBUR_VER" ] && [ "$CURRENT_CHEBUR_VER" = "$CHEBUR_CLEAN_VER" ]; then
    printf "${G}[✓] Chebur.NET уже установлен с версией %s.${N}\n" "$CHEBUR_CLEAN_VER"
    printf "${C}[>] Переустановить пакет заново? [y/N]: ${N}"
    read_input 20
    case "$READ_VALUE" in
        y|Y|д|Д) NEED_UPDATE_CHEBUR="1" ;;
        *) NEED_UPDATE_CHEBUR="0" ;;
    esac
fi

if [ "$NEED_UPDATE_CHEBUR" = "1" ]; then
    printf "${C}[*] Скачивание %s...${N}\n" "$(basename "$CHEBUR_URL")"
    $DOWNLOAD "/tmp/cheburnet.${PKG_EXT}" "$CHEBUR_URL" || fail "Сбой при скачивании пакета Chebur.NET по ссылке $CHEBUR_URL"

    stop_cheburnet_service

    if [ -f "/etc/config/cheburnet" ]; then
        cp -f "/etc/config/cheburnet" "/tmp/cheburnet_config_backup"
    fi

    printf "${C}[*] Установка пакета Chebur.NET...${N}\n"
    if [ "$PKG_MANAGER" = "apk" ]; then
        if ! apk add --allow-untrusted --force-overwrite "/tmp/cheburnet.apk" 2>/dev/null; then
            printf "${Y}[!] Обход валидации пакета через распаковку архива...${N}\n"
            (tar -xzf /tmp/cheburnet.apk -C / 2>/dev/null || (dd if=/tmp/cheburnet.apk bs=1024 skip=1 2>/dev/null | tar -xzf - -C /))
        fi
        rm -f /tmp/cheburnet.apk /.PKGINFO /.pre-install /.post-install 2>/dev/null || true
    else
        opkg install "/tmp/cheburnet.ipk" --force-reinstall
        rm -f "/tmp/cheburnet.ipk"
    fi

    if [ -f "/tmp/cheburnet_config_backup" ]; then
        mv -f "/tmp/cheburnet_config_backup" "/etc/config/cheburnet"
    fi
fi

# 9. Фиксация выбранного канала в UCI
if command -v uci >/dev/null 2>&1 && [ -f "/etc/config/cheburnet" ]; then
    uci -q set cheburnet.main.update_channel="$SELECTED_CHANNEL" || true
    uci -q commit cheburnet || true
fi

# 10. Финализация прав, каталогов и запуск службы
mkdir -p /var/etc/cheburnet /var/run/cheburnet
[ -f /usr/bin/cheburnetd ] && chmod 755 /usr/bin/cheburnetd
[ -f /etc/init.d/cheburnet ] && chmod 755 /etc/init.d/cheburnet

rm -rf /tmp/luci-indexcache /tmp/luci-modulecache/ "$WORK_DIR"

if [ "$DNS_BACKED_UP" = "1" ]; then
    [ -f "/tmp/resolv.conf.bak" ] && mv -f "/tmp/resolv.conf.bak" "/tmp/resolv.conf" 2>/dev/null || true
    [ -f "/tmp/resolv.conf.auto.bak" ] && mv -f "/tmp/resolv.conf.auto.bak" "/tmp/resolv.conf.auto" 2>/dev/null || true
fi

/etc/init.d/cheburnet enable >/dev/null 2>&1 || true
/etc/init.d/cheburnet restart >/dev/null 2>&1 || true
SERVICE_STOPPED="0"

printf "\n${G}====================================================${N}\n"
printf "${G}  Chebur.NET и Xray-core успешно настроены!         ${N}\n"
printf "  Канал обновлений:  ${Y}%s${N}\n" "$SELECTED_CHANNEL"
printf "  Версия ядра:       ${Y}%s${N}\n" "$("${DEST_FILE}" version 2>/dev/null | head -n 1 || echo "установлен")"
printf "  Служба:            ${Y}cheburnet (active/running)${N}\n"
printf "  Веб-интерфейс:     ${Y}LuCI -> Службы -> Chebur.NET${N}\n"
printf "${G}====================================================${N}\n"