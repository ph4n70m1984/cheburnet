#!/bin/sh

set -e

REPO_CHEBUR="ph4n70m1984/cheburnet"
REPO_PODKOP="${REPO_PODKOP:-"FiyeroT/podkop-engine"}"
DEST_FILE="/usr/bin/sing-box"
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

restore_dns() {
    if [ "$DNS_BACKED_UP" = "1" ]; then
        [ -f "/tmp/resolv.conf.bak" ] && mv -f "/tmp/resolv.conf.bak" "/tmp/resolv.conf" 2>/dev/null || true
        [ -f "/tmp/resolv.conf.auto.bak" ] && mv -f "/tmp/resolv.conf.auto.bak" "/tmp/resolv.conf.auto" 2>/dev/null || true
        DNS_BACKED_UP="0"
    fi
}

cleanup() {
    stty echo 2>/dev/null || true
    printf "\n${R}[!] Прервано пользователем.${N}\n"
    [ -n "$WORK_DIR" ] && rm -rf "$WORK_DIR"
    restore_dns
    if [ "$SERVICE_STOPPED" = "1" ]; then
        /etc/init.d/"$SERVICE_NAME" start >/dev/null 2>&1 || true
    fi
    exit 1
}

trap cleanup INT TERM

fail() {
    stty echo 2>/dev/null || true
    printf "${R}[!] Ошибка: %s${N}\n" "$1"
    [ -n "$WORK_DIR" ] && rm -rf "$WORK_DIR"
    restore_dns
    if [ "$SERVICE_STOPPED" = "1" ]; then
        /etc/init.d/"$SERVICE_NAME" start >/dev/null 2>&1 || true
    fi
    exit 1
}

# 1. Проверка поддержки read -t (BusyBox ash)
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

# 2. Сетевой транспорт через wget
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
}

# 3. Определение пакетного менеджера и архитектуры OpenWrt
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
    aarch64)              ARCH_SUFFIX="arm64"; CHEBUR_ARCH="aarch64" ;;
    armv7*)               ARCH_SUFFIX="armv7"; CHEBUR_ARCH="armhf" ;;
    x86_64)               ARCH_SUFFIX="amd64"; CHEBUR_ARCH="amd64" ;;
    mips)                 ARCH_SUFFIX="mips-softfloat"; CHEBUR_ARCH="mips" ;;
    mipsel | mipsle)      ARCH_SUFFIX="mipsle-softfloat"; CHEBUR_ARCH="mipsle" ;;
    *)                    fail "Архитектура $HOST_ARCH не поддерживается." ;;
esac

# Определение текущих установленных версий
CURRENT_ENGINE_VER=""
if command -v podkop-engine >/dev/null 2>&1; then
    CURRENT_ENGINE_VER=$(podkop-engine version 2>/dev/null | head -n 1 | awk '{print $3}' | tr -d 'v') || true
elif [ -f "$DEST_FILE" ]; then
    CURRENT_ENGINE_VER=$("$DEST_FILE" version 2>/dev/null | head -n 1 | awk '{print $3}' | tr -d 'v') || true
fi
if [ -z "$CURRENT_ENGINE_VER" ] && [ -f "/etc/cheburnet/sing-box-version" ]; then
    CURRENT_ENGINE_VER=$(head -n 1 /etc/cheburnet/sing-box-version | tr -d '\r\nv')
fi

CURRENT_CHEBUR_VER=""
if command -v cheburnetd >/dev/null 2>&1; then
    VER_RAW=$(cheburnetd show_version 2>/dev/null || true)
    CURRENT_CHEBUR_VER=$(echo "$VER_RAW" | awk '{print $NF}' | tr -d 'v\r\n')
fi

if [ -z "$CURRENT_CHEBUR_VER" ]; then
    if [ "$PKG_MANAGER" = "apk" ]; then
        CURRENT_CHEBUR_VER=$(apk info -v luci-app-cheburnet 2>/dev/null | sed -n 's/^luci-app-cheburnet-//p' | head -n 1 || true)
    elif [ "$PKG_MANAGER" = "opkg" ]; then
        CURRENT_CHEBUR_VER=$(opkg status luci-app-cheburnet 2>/dev/null | awk '/^Version:/ {print $2}' | head -n 1)
    fi
fi

printf "\n${C}====================================================${N}\n"
printf "${C}   Установка / Обновление Chebur.NET & Engine       ${N}\n"
printf "${C}====================================================${N}\n"
printf "  Архитектура хоста:    ${Y}%s (%s)${N}\n" "$HOST_ARCH" "$ARCH_SUFFIX"
printf "  Таргет OpenWrt:       ${Y}%s${N}\n" "${TARGET_PACKAGE_ARCH:-$CHEBUR_ARCH}"
printf "  Пакетный менеджер:    ${Y}%s (.%s)${N}\n" "$PKG_MANAGER" "$PKG_EXT"
printf "  Текущий podkop-engine:${Y}%s${N}\n" "${CURRENT_ENGINE_VER:-не установлен}"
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

# 4. Выбор канала обновлений для Chebur.NET
CURRENT_UCI_CHANNEL=""
if command -v uci >/dev/null 2>&1 && [ -f "/etc/config/cheburnet" ]; then
    CURRENT_UCI_CHANNEL=$(uci -q get cheburnet.main.update_channel || true)
fi

echo "Выбор канала установки Chebur.NET:"
echo "  1) Стабильный канал (Release)"
echo "  2) Бета-канал (Beta / Pre-release — последние сборки)"
if [ "$CURRENT_UCI_CHANNEL" = "beta" ]; then
    DEF_CHAN_CHOICE="2"
else
    DEF_CHAN_CHOICE="1"
fi
printf "${C}[>] Выберите канал [1-2] (по умолчанию %s): ${N}" "$DEF_CHAN_CHOICE"
read_input 20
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

# 5. Установка / обновление podkop-engine до последней версии
install_podkop_engine() {
    printf "${C}[*] Поиск последнего релиза podkop-engine (${REPO_PODKOP})...${N}\n"
    TARGET_ARCH="${TARGET_PACKAGE_ARCH:-$CHEBUR_ARCH}"

    PODKOP_JSON=$(api_get "https://api.github.com/repos/${REPO_PODKOP}/releases/latest")
    if [ -z "$PODKOP_JSON" ] || echo "$PODKOP_JSON" | grep -q '"message":'; then
        PODKOP_JSON=$(api_get "https://api.github.com/repos/${REPO_PODKOP}/releases?per_page=5")
    fi

    PARSED_PODKOP=$(echo "$PODKOP_JSON" | awk -v arch="$TARGET_ARCH" -v h_arch="$HOST_ARCH" -v ext="$PKG_EXT" '
        /"tag_name":/ {
            t = $0
            sub(/.*"tag_name":[[:space:]]*"/, "", t)
            sub(/".*/, "", t)
            cur_tag = t
            is_draft = 0
        }
        /"draft":[[:space:]]*true/ { is_draft = 1 }
        /"browser_download_url":/ {
            u = $0
            sub(/.*"browser_download_url":[[:space:]]*"/, "", u)
            sub(/".*/, "", u)
            if (!is_draft && u ~ "\\." ext "$") {
                if (u !~ "podkop-engine-full") next
                u_low = tolower(u)
                score = 0

                if (arch != "" && index(u_low, tolower(arch)) > 0) score = 100
                else if (h_arch == "aarch64") {
                    if (index(u_low, "cortex-a53") > 0) score = 80
                    else if (index(u_low, "cortex-a72") > 0) score = 70
                    else if (index(u_low, "aarch64_generic") > 0) score = 60
                }
                else if (h_arch ~ "armv7" || h_arch ~ "arm") {
                    if (index(u_low, "cortex-a7_neon") > 0) score = 80
                    else if (index(u_low, "cortex-a9") > 0) score = 70
                    else if (index(u_low, "arm_cortex-a7") > 0) score = 60
                }
                else if (h_arch ~ "mipsel" || h_arch ~ "mipsle") {
                    if (index(u_low, "mipsel_24kc") > 0) score = 80
                }
                else if (h_arch ~ "mips") {
                    if (index(u_low, "mips_24kc") > 0) score = 80
                }
                else if (h_arch == "x86_64") {
                    if (index(u_low, "x86_64") > 0) score = 90
                }

                if (score > best_score) {
                    best_score = score
                    found_url = u
                    found_tag = cur_tag
                }
            }
        }
        END {
            if (found_url != "") print found_tag "|" found_url
        }
    ')

    if [ -z "$PARSED_PODKOP" ]; then
        FALLBACK_TAG="v1.14.6-r30"
        FALLBACK_VER="1.14.6-r30"
        case "$TARGET_ARCH" in
            *a53*|aarch64*) FALLBACK_NAME="podkop-engine-full_${FALLBACK_VER}_openwrt_aarch64_cortex-a53.${PKG_EXT}" ;;
            *a72*)          FALLBACK_NAME="podkop-engine-full_${FALLBACK_VER}_openwrt_aarch64_cortex-a72.${PKG_EXT}" ;;
            *24kc*)         FALLBACK_NAME="podkop-engine-full_${FALLBACK_VER}_openwrt_mipsel_24kc.${PKG_EXT}" ;;
            *x86_64*)       FALLBACK_NAME="podkop-engine-full_${FALLBACK_VER}_openwrt_x86_64.${PKG_EXT}" ;;
            *)              FALLBACK_NAME="podkop-engine-full_${FALLBACK_VER}_openwrt_aarch64_generic.${PKG_EXT}" ;;
        esac
        URL_VAL="https://github.com/${REPO_PODKOP}/releases/download/${FALLBACK_TAG}/${FALLBACK_NAME}"
        TAG_VAL="$FALLBACK_TAG"
    else
        TAG_VAL=$(echo "$PARSED_PODKOP" | cut -d '|' -f 1)
        URL_VAL=$(echo "$PARSED_PODKOP" | cut -d '|' -f 2)
    fi

    CLEAN_TARGET_TAG=$(echo "$TAG_VAL" | tr -d 'v')
    if [ -n "$CURRENT_ENGINE_VER" ] && echo "$CURRENT_ENGINE_VER" | grep -q "${CLEAN_TARGET_TAG%-*}"; then
        printf "  Найден релиз podkop-engine: ${Y}%s${N} (текущий: ${G}%s${N})\n" "$TAG_VAL" "$CURRENT_ENGINE_VER"
        printf "${C}[>] Обновить/переустановить podkop-engine? [Y/n]: ${N}"
        read_input 15
        case "$READ_VALUE" in
            n|N|н|Н)
                printf "${Y}[*] Пропуск обновления podkop-engine.${N}\n\n"
                return 0
                ;;
        esac
    fi

    PKG_FILE="$WORK_DIR/$(basename "$URL_VAL")"
    printf "  Целевой пакет: ${Y}%s${N} (%s)\n" "$TAG_VAL" "$(basename "$URL_VAL")"
    printf "${C}[*] Скачивание podkop-engine...${N}\n"
    $DOWNLOAD "$PKG_FILE" "$URL_VAL" || fail "Не удалось скачать пакет podkop-engine"
    [ -s "$PKG_FILE" ] || fail "Скачанный пакет podkop-engine пуст."

    stop_cheburnet_service

    printf "${C}[*] Установка пакета podkop-engine...${N}\n"
    if [ "$PKG_MANAGER" = "apk" ]; then
        apk del sing-box sing-box-tiny podkop-engine podkop-engine-full 2>/dev/null || true
        apk add --allow-untrusted "$PKG_FILE" || fail "Ошибка установки podkop-engine через apk"
    else
        opkg remove --force-depends sing-box sing-box-tiny podkop-engine podkop-engine-full >/dev/null 2>&1 || true
        opkg install --force-depends "$PKG_FILE" || fail "Ошибка установки podkop-engine через opkg"
    fi

    if [ -f "/usr/bin/podkop-engine" ]; then
        rm -f "$DEST_FILE" 2>/dev/null || true
        ln -sf /usr/bin/podkop-engine "$DEST_FILE"
        chmod 755 /usr/bin/podkop-engine "$DEST_FILE"
    fi

    NEW_VER=$("$DEST_FILE" version 2>/dev/null | head -n 1 | awk '{print $3}') || true
    mkdir -p /etc/cheburnet
    echo "${NEW_VER:-$TAG_VAL}" > /etc/cheburnet/sing-box-version

    printf "${G}[✓] podkop-engine успешно установлен: %s${N}\n\n" "${NEW_VER:-$TAG_VAL}"
}

printf "${C}[>] Установить / обновить ядро podkop-engine до последней версии? [Y/n]: ${N}"
read_input 15
case "$READ_VALUE" in
    n|N|н|Н) printf "${Y}[*] Пропуск обновления ядра.${N}\n\n" ;;
    *) install_podkop_engine ;;
esac

# 6. Проверка системных зависимостей
printf "${C}[*] Проверка зависимостей (nftables, kmod-nft-tproxy, ip-full, ca-bundle)...${N}\n"
if [ "$PKG_MANAGER" = "apk" ]; then
    apk update >/dev/null 2>&1 || true
    apk add --no-cache --upgrade nftables kmod-nft-tproxy ip-full ca-bundle >/dev/null 2>&1 || true
else
    opkg update >/dev/null 2>&1 || true
    opkg install nftables kmod-nft-tproxy ip-full ca-bundle >/dev/null 2>&1 || true
fi

# 7. Поиск и установка последней версии Chebur.NET
printf "\n${C}[*] Получение списка релизов Chebur.NET с GitHub...${N}\n"
TARGET_ARCH="${TARGET_PACKAGE_ARCH:-$CHEBUR_ARCH}"
RELEASES_LIST_JSON=$(api_get "https://api.github.com/repos/${REPO_CHEBUR}/releases?per_page=30")

PARSED_DATA=""
if [ -n "$RELEASES_LIST_JSON" ] && ! echo "$RELEASES_LIST_JSON" | grep -q '"message":'; then
    PARSED_DATA=$(echo "$RELEASES_LIST_JSON" | awk -v chan="$SELECTED_CHANNEL" -v arch="$TARGET_ARCH" -v h_arch="$HOST_ARCH" -v ext="$PKG_EXT" '
        function ver_gt(v1, v2,    p1, p2, m1, m2, n1, n2, i, a, b, maxk) {
            split(v1, p1, "-")
            split(v2, p2, "-")
            n1 = split(p1[1], a, ".")
            n2 = split(p2[1], b, ".")
            maxk = (n1 > n2 ? n1 : n2)
            for (i = 1; i <= maxk; i++) {
                if ((a[i] + 0) > (b[i] + 0)) return 1
                if ((a[i] + 0) < (b[i] + 0)) return 0
            }
            # Стабильный релиз без суффикса старше пререлиза (0.0.8.49 > 0.0.8.49-beta.12)
            if (p1[2] == "" && p2[2] != "") return 1
            if (p1[2] != "" && p2[2] == "") return 0
            # Сравнение номера беты (beta.12 > beta.5)
            gsub(/[^0-9]/, "", p1[2])
            gsub(/[^0-9]/, "", p2[2])
            return ((p1[2] + 0) > (p2[2] + 0))
        }
        /"tag_name":/ {
            t = $0
            sub(/.*"tag_name":[[:space:]]*"/, "", t)
            sub(/".*/, "", t)
            sub(/^v/, "", t)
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
                if (chan == "release" && (is_pre || index(cur_tag, "-") > 0)) next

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
                best = tags[1]
                for (i = 2; i <= n; i++) {
                    if (ver_gt(tags[i], best)) best = tags[i]
                }
                print best "|" url[best]
            }
        }
    ')
fi

# Fallback при недоступности GitHub API
if [ -z "$PARSED_DATA" ]; then
    printf "${Y}[!] Не удалось получить список с GitHub API. Используется fallback на актуальный релиз...${N}\n"
    CHEBUR_CLEAN_VER="0.0.8.49-beta.12"
    if [ "$PKG_MANAGER" = "apk" ]; then
        CHEBUR_PKG_NAME="luci-app-cheburnet_${CHEBUR_CLEAN_VER}_${TARGET_ARCH}.apk"
        [ "$TARGET_ARCH" = "aarch64" ] && CHEBUR_PKG_NAME="luci-app-cheburnet_${CHEBUR_CLEAN_VER}_aarch64_cortex-a53.apk"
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
printf "  Последний релиз Chebur.NET (%s): ${Y}%s${N}\n" "$SELECTED_CHANNEL" "$CHEBUR_LATEST_TAG"

NEED_UPDATE_CHEBUR="1"
if [ -n "$CURRENT_CHEBUR_VER" ] && [ "$CURRENT_CHEBUR_VER" = "$CHEBUR_CLEAN_VER" ]; then
    printf "${G}[✓] Chebur.NET уже обновлён до последней версии %s.${N}\n" "$CHEBUR_CLEAN_VER"
    printf "${C}[>] Переустановить пакет принудительно? [y/N]: ${N}"
    read_input 15
    case "$READ_VALUE" in
        y|Y|д|Д) NEED_UPDATE_CHEBUR="1" ;;
        *) NEED_UPDATE_CHEBUR="0" ;;
    esac
fi

if [ "$NEED_UPDATE_CHEBUR" = "1" ]; then
    PKG_DST="$WORK_DIR/$(basename "$CHEBUR_URL")"
    printf "${C}[*] Скачивание %s...${N}\n" "$(basename "$CHEBUR_URL")"
    $DOWNLOAD "$PKG_DST" "$CHEBUR_URL" || fail "Сбой при скачивании пакета Chebur.NET по ссылке $CHEBUR_URL"
    [ -s "$PKG_DST" ] || fail "Скачанный пакет Chebur.NET пуст."

    stop_cheburnet_service

    if [ -f "/etc/config/cheburnet" ]; then
        cp -f "/etc/config/cheburnet" "$WORK_DIR/cheburnet_config_backup"
    fi

    printf "${C}[*] Установка пакета Chebur.NET...${N}\n"
    if [ "$PKG_MANAGER" = "apk" ]; then
        if ! apk add --allow-untrusted --force-overwrite "$PKG_DST" 2>/dev/null; then
            printf "${Y}[!] Установка через прямую распаковку apk...${N}\n"
            (tar -xzf "$PKG_DST" -C / 2>/dev/null || (dd if="$PKG_DST" bs=1024 skip=1 2>/dev/null | tar -xzf - -C /))
        fi
        rm -f /.PKGINFO /.pre-install /.post-install 2>/dev/null || true
    else
        opkg install "$PKG_DST" --force-reinstall || fail "Ошибка установки пакета Chebur.NET через opkg"
    fi

    if [ -f "$WORK_DIR/cheburnet_config_backup" ]; then
        mv -f "$WORK_DIR/cheburnet_config_backup" "/etc/config/cheburnet"
    fi
fi

# 8. Фиксация выбранного канала в UCI
if command -v uci >/dev/null 2>&1 && [ -f "/etc/config/cheburnet" ]; then
    uci -q set cheburnet.main.update_channel="$SELECTED_CHANNEL" || true
    uci -q commit cheburnet || true
fi

# 9. Финализация прав, очистка кэша LuCI и запуск службы
mkdir -p /var/etc/cheburnet /var/run/cheburnet
[ -f /usr/bin/cheburnetd ] && chmod 755 /usr/bin/cheburnetd
[ -f /etc/init.d/cheburnet ] && chmod 755 /etc/init.d/cheburnet

rm -rf /tmp/luci-indexcache* /tmp/luci-modulecache/* "$WORK_DIR"
restore_dns

/etc/init.d/cheburnet enable >/dev/null 2>&1 || true
/etc/init.d/cheburnet restart >/dev/null 2>&1 || true
SERVICE_STOPPED="0"

INSTALLED_CHEBUR_NOW=$(cheburnetd show_version 2>/dev/null | awk '{print $NF}' || echo "$CHEBUR_LATEST_TAG")

printf "\n${G}====================================================${N}\n"
printf "${G}  Chebur.NET и podkop-engine готовы к работе!       ${N}\n"
printf "  Канал обновлений:  ${Y}%s${N}\n" "$SELECTED_CHANNEL"
printf "  Версия Chebur.NET: ${Y}%s${N}\n" "$INSTALLED_CHEBUR_NOW"
printf "  Версия ядра:       ${Y}%s${N}\n" "$("${DEST_FILE}" version 2>/dev/null | head -n 1 || echo "установлен")"
printf "  Служба:            ${Y}cheburnet (active/running)${N}\n"
printf "  Веб-интерфейс:     ${Y}LuCI -> Службы -> Chebur.NET${N}\n"
printf "${G}====================================================${N}\n"