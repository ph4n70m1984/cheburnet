'use strict';
'require baseclass';
'require form';
'require uci';

return baseclass.extend({
    categories: [
        // Региональные и обход блокировок / геоблока
        { tag: 'russia_inside', title: 'Россия (внутри) — сводный набор ограниченных в РФ ресурсов [Proxy]' },
        { tag: 'geoblock', title: 'Геоблок — зарубежные сервисы с закрытым доступом из РФ [Proxy]' },
        { tag: 'refilter', title: 'Re:filter — выверенный список маршрутов и геоблока [Proxy]' },
        { tag: 'ru_blocked', title: 'Региональный список RU (очищенный) [Proxy]' },
        { tag: 'ru_blocked_all', title: 'Региональный список RU (полный) [Proxy]' },
        { tag: 'antifilter', title: 'Antifilter Community — список маршрутизации сообщества [Proxy]' },
        { tag: 'russia_outside', title: 'Россия (снаружи) — сервисы РФ для доступа из-за рубежа [Proxy]' },

        // Прямые списки (Direct)
        { tag: 'ru_whitelist', title: 'Белый список РФ — Госуслуги, банки, маркетплейсы, капчи [Direct]' },
        { tag: 'ru_domains', title: 'Рунет и СНГ — .ru, .рф, .su и компании РФ [Direct]' },
        { tag: 'ru_only_inside', title: 'Только из РФ — госпорталы и сервисы без доступа извне [Direct]' },
        { tag: 'push', title: 'Push-уведомления — Apple APNs, Google FCM, MiPush [Direct]' },
        { tag: 'captive_ntp_stun', title: 'Captive Portal, NTP и STUN — время и проверка сети [Direct]' },
        { tag: 'steam_cdn', title: 'Steam CDN — скачивание игр и обновлений напрямую [Direct]' },
        { tag: 'consoles_cdn', title: 'CDN загрузок приставок — Xbox, PSN, Nintendo, Quest [Direct]' },
        { tag: 'google_services', title: 'Сервисы Google (без YouTube и Gemini) [Direct]' },
        { tag: 'smart_cars', title: 'Умные автомобили и электрокары [Direct]' },

        // Нейросети и ИИ
        { tag: 'ai_all', title: 'Нейросети и ИИ (все) — OpenAI, Claude, Gemini, Cursor и др. [Proxy]' },
        { tag: 'openai', title: 'OpenAI — ChatGPT, Sora, GPT API [Proxy]' },
        { tag: 'anthropic', title: 'Anthropic — Claude AI, Claude Code, API [Proxy]' },
        { tag: 'google_ai', title: 'Google AI — Gemini, AI Studio, NotebookLM [Proxy]' },
        { tag: 'xai', title: 'xAI — Grok и API [Proxy]' },
        { tag: 'openrouter', title: 'OpenRouter, Poe, Groq и Mistral [Proxy]' },
        { tag: 'cursor', title: 'Cursor, OpenCode, Windsurf и AI-кодинг [Proxy]' },
        { tag: 'perplexity', title: 'Perplexity AI и поисковые нейросети [Proxy]' },
        { tag: 'copilot', title: 'GitHub & Microsoft Copilot [Proxy]' },
        { tag: 'deepseek', title: 'DeepSeek и Manus [Proxy]' },
        { tag: 'midjourney', title: 'Midjourney, Flux и Civitai [Proxy]' },
        { tag: 'elevenlabs', title: 'ElevenLabs, Suno, Udio и Runway [Proxy]' },
        { tag: 'huggingface', title: 'Hugging Face, Ollama и Character.AI [Proxy]' },
        { tag: 'ai_video', title: 'Генерация ИИ-видео — Kling, Hailuo, Luma, Pika, HeyGen [Proxy]' },
        { tag: 'ai_cloud_gpu', title: 'Облачные GPU и ИИ-инференс — RunPod, Vast.ai, Fal.ai [Proxy]' },

        // Медиа, стриминг и трекеры
        { tag: 'youtube', title: 'YouTube — видео, Music, Studio и googlevideo [Proxy]' },
        { tag: 'youtube_images', title: 'YouTube — только превью, аватарки и интерфейс [Proxy]' },
        { tag: 'twitch', title: 'Twitch — стримы, чат и видеопотоки [Proxy]' },
        { tag: 'twitch_ads', title: 'Twitch — без рекламы и 1080p+ [Proxy]' },
        { tag: 'kick', title: 'Kick — стриминговая платформа [Proxy]' },
        { tag: 'spotify', title: 'Spotify — музыкальный стриминг и CDN [Proxy]' },
        { tag: 'netflix', title: 'Netflix — видеопотоки и статика [Proxy]' },
        { tag: 'tiktok', title: 'TikTok и медиа-CDN ByteDance [Proxy]' },
        { tag: 'hdrezka', title: 'HDRezka и балансеры [Proxy]' },
        { tag: 'anime', title: 'Аниме — Shikimori, AnimeGO, Jut.su, Kodik, Anilibria [Proxy]' },
        { tag: 'pinterest', title: 'Pinterest и серверы изображений [Proxy]' },
        { tag: 'soundcloud_music', title: 'SoundCloud, Deezer, Tidal и Genius [Proxy]' },
        { tag: 'rutracker_lampa', title: 'RuTracker, Lampa, KinoPub и Flibusta [Proxy]' },
        { tag: 'patreon_creators', title: 'Patreon, Medium, Substack, DeviantArt и Pixiv [Proxy]' },
        { tag: 'tmdb_metadata', title: 'Постеры и базы фильмов — TMDB, IMDb, Last.fm [Proxy]' },
        { tag: 'streaming_west', title: 'Зарубежные кинотеатры — Disney+, Max, Prime Video, Plex [Proxy]' },
        { tag: 'books_archives', title: 'Архивы и библиотеки — Wayback, Sci-Hub, LibGen, Z-Library [Proxy]' },
        { tag: 'podcasts_radio', title: 'Подкасты, радио и аудиокниги [Proxy]' },

        // Соцсети и мессенджеры
        { tag: 'telegram', title: 'Telegram — мессенджер, веб и DC1–DC5 [Proxy]' },
        { tag: 'discord', title: 'Discord — чаты, CDN и голосовые серверы [Proxy]' },
        { tag: 'discord_voice', title: 'Discord Voice — голосовые каналы и звонки [Proxy]' },
        { tag: 'meta', title: 'Meta — Instagram, Facebook, Threads [Proxy]' },
        { tag: 'twitter', title: 'X (Twitter) и медиа-CDN [Proxy]' },
        { tag: 'whatsapp', title: 'WhatsApp — мессенджер и звонки [Proxy]' },
        { tag: 'messengers', title: 'Signal, Viber, TeamSpeak и Matrix [Proxy]' },
        { tag: 'reddit', title: 'Reddit и медиа-CDN [Proxy]' },
        { tag: 'zoom_teams', title: 'Zoom, Google Meet, MS Teams, Webex и Slack [Proxy]' },
        { tag: 'linkedin', title: 'LinkedIn, Glassdoor и Indeed [Proxy]' },

        // Игры и консоли
        { tag: 'games_all', title: 'Игры и игровые платформы (все) [Proxy]' },
        { tag: 'steam', title: 'Steam — магазин, сообщество и CDN [Proxy]' },
        { tag: 'epicgames', title: 'Epic Games — EGS, Fortnite, Unreal, EAC [Proxy]' },
        { tag: 'ubisoft', title: 'Ubisoft Connect [Proxy]' },
        { tag: 'warthunder', title: 'War Thunder и Gaijin [Proxy]' },
        { tag: 'blizzard', title: 'Battle.net (Activision Blizzard) [Proxy]' },
        { tag: 'callofduty', title: 'Call of Duty и Demonware [Proxy]' },
        { tag: 'riot', title: 'Riot Games — Valorant, LoL, TFT [Proxy]' },
        { tag: 'origin', title: 'EA / Origin — EA App, Apex, Battlefield [Proxy]' },
        { tag: 'consoles_all', title: 'Игровые приставки (все) — Xbox, PSN, Nintendo, VR [Proxy]' },
        { tag: 'xbox', title: 'Xbox Live и Game Pass [Proxy]' },
        { tag: 'playstation', title: 'PlayStation Network (PSN) [Proxy]' },
        { tag: 'nintendo', title: 'Nintendo Switch / Switch 2 [Proxy]' },
        { tag: 'handheld_consoles', title: 'Портативные приставки и эмуляторы — Steam Deck, RetroArch [Proxy]' },
        { tag: 'gog', title: 'GOG и CD Projekt RED [Proxy]' },
        { tag: 'wargaming', title: 'Wargaming [Proxy]' },
        { tag: 'hoyoverse', title: 'HoYoverse и Kuro Games [Proxy]' },
        { tag: 'minecraft', title: 'Minecraft и моддинг — Mojang, CurseForge, Modrinth [Proxy]' },
        { tag: 'rockstar', title: 'Rockstar Games и 2K [Proxy]' },
        { tag: 'pubg', title: 'PUBG, DayZ, VRChat, PoE, Warframe и античиты [Proxy]' },
        { tag: 'roblox', title: 'Roblox [Proxy]' },
        { tag: 'supercell', title: 'Supercell [Proxy]' },
        { tag: 'escapefromtarkov', title: 'Escape from Tarkov [Proxy]' },
        { tag: 'faceit', title: 'FACEIT [Proxy]' },
        { tag: 'game_backends', title: 'Сетевые движки игр — Photon, Vivox, PlayFab, EOS [Proxy]' },
        { tag: 'cs2_dota2', title: 'Valve Matchmaking — CS2, Dota 2, Deadlock [Proxy]' },
        { tag: 'survival_coop', title: 'Кооп-выживачи — Rust, DBD, Helldivers 2, Palworld [Proxy]' },
        { tag: 'mmorpg', title: 'MMORPG — PoE 1/2, GW2, FFXIV, ESO, Albion [Proxy]' },
        { tag: 'netease_tencent_games', title: 'NetEase и Level Infinite — Marvel Rivals, Delta Force [Proxy]' },
        { tag: 'meta_quest', title: 'VR-гарнитуры — Meta Quest, Pico, Virtual Desktop [Proxy]' },

        // Разработка, инфраструктура и сервисы
        { tag: 'github', title: 'GitHub [Proxy]' },
        { tag: 'docker', title: 'Docker Hub и реестр образов [Proxy]' },
        { tag: 'hodca', title: 'Центры сертификации (OCSP / CRL) [Proxy]' },
        { tag: 'jetbrains', title: 'JetBrains и Android Studio [Proxy]' },
        { tag: 'gitlab_notion', title: 'GitLab, Atlassian, Notion, Miro и Linear [Proxy]' },
        { tag: 'figma_adobe', title: 'Figma, Canva, Adobe Creative Cloud [Proxy]' },
        { tag: 'pkg_registries', title: 'Пакетные менеджеры — npm, PyPI, Crates, Go, OpenWrt [Proxy]' },
        { tag: 'paas_db', title: 'PaaS и облачные БД — Vercel, Supabase, Fly.io, Render [Proxy]' },
        { tag: 'captcha_auth', title: 'Капчи и SSO — Turnstile, reCAPTCHA, hCaptcha [Proxy]' },
        { tag: 'cloud_gaming_remote', title: 'Облачный гейминг и удалённый доступ — GeForce NOW, Parsec, AnyDesk [Proxy]' },
        { tag: 'cloud_storage', title: 'Облачные хранилища — MEGA, Dropbox, WeTransfer, GoFile [Proxy]' },
        { tag: 'gamedev_3d', title: '3D-графика, CAD и геймдев — Unity, Autodesk, Blender [Proxy]' },
        { tag: 'security_passwords', title: 'Пароли и безопасность — Bitwarden, 1Password, Proton [Proxy]' },
        { tag: 'smarthome_iot', title: 'Умный дом и 3D-печать — Home Assistant, Bambu Lab, Tuya [Proxy]' },
        { tag: 'smarttv_apps', title: 'Smart TV — Samsung Tizen и LG webOS [Proxy]' },
        { tag: 'tv_boxes', title: 'ТВ-приставки — Apple TV, Android TV, Shield, Fire TV [Proxy]' },
        { tag: 'linux_repos', title: 'Репозитории Linux — Flathub, Arch, Proxmox, Ubuntu [Proxy]' },
        { tag: 'speedtest', title: 'Speedtest и проверка IP [Proxy]' },
        { tag: 'doh_dot_dns', title: 'Публичные шифрованные DNS (DoH / DoT) [Proxy]' },
        { tag: 'cloudflare', title: 'Cloudflare CDN (подсети) [Proxy]' },
        { tag: 'cloudfront', title: 'Amazon CloudFront (подсети) [Proxy]' },
        { tag: 'fastly', title: 'Fastly CDN [Proxy]' },
        { tag: 'hetzner', title: 'Hetzner (подсети) [Proxy]' },
        { tag: 'ovh', title: 'OVHcloud (подсети) [Proxy]' },
        { tag: 'digitalocean', title: 'DigitalOcean (подсети) [Proxy]' },
        { tag: 'vps_clouds', title: 'Облачные VPS — Oracle, Vultr, Linode, Scaleway [Proxy]' },
        { tag: 'crypto', title: 'Криптовалюты и Web3 — Bybit, Binance, OKX, TradingView [Proxy]' },
        { tag: 'paypal_fintech', title: 'PayPal, Wise, Revolut и Stripe [Proxy]' },
        { tag: 'news', title: 'СМИ и новости [Proxy]' },
        { tag: 'torrent', title: 'Торренты и трекеры [Proxy]' },
        { tag: 'tor', title: 'Tor и анонимайзеры [Proxy]' },
        { tag: 'porn', title: 'Сайты 18+ (Adult) [Proxy]' },
        { tag: 'travel_booking', title: 'Путешествия и бронь — Booking, Airbnb, Aviasales/Skyscanner [Proxy]' },
        { tag: 'shopping_global', title: 'Зарубежный шопинг — iHerb, Amazon, eBay, Poizon, IKEA [Proxy]' },
        { tag: 'edtech_learning', title: 'Обучение — Coursera, Udemy, Quizlet, Duolingo, LeetCode [Proxy]' },
        { tag: 'freelance_remote', title: 'Фриланс и удалёнка — Upwork, Fiverr, Deel [Proxy]' },
        { tag: 'sports_fitness', title: 'Спорт и фитнес — Strava, Garmin, Zwift, Flashscore [Proxy]' },

        // Блокировка рекламы, трекеров и угроз
        { tag: 'ads_hagezi_pro', title: 'Реклама и трекеры (Hagezi Pro) [Block]' },
        { tag: 'android_ads_block', title: 'Реклама в играх и приложениях Android [Block]' },
        { tag: 'win_spy', title: 'Телеметрия Windows [Block]' },
        { tag: 'xiaomi_smarttv_ads', title: 'Реклама Xiaomi HyperOS/MIUI и Smart TV [Block]' },
        { tag: 'gambling_block', title: 'Казино, букмекеры и слоты [Block]' },
        { tag: 'phishing_malware_block', title: 'Фишинг, скам и вредоносные сайты [Block]' },
        { tag: 'telemetry_mobile_block', title: 'Телеметрия смартфонов и мобильных SDK [Block]' },
        { tag: 'et_spamhaus_block', title: 'IP-угрозы: Emerging Threats, Spamhaus DROP, FireHOL [Block]' },
        { tag: 'hagezi_tif_ip_block', title: 'IP-угрозы: HaGeZi TIF и FireHOL Webclient [Block]' },
        { tag: 'botnet_attackers_ip_block', title: 'IP-угрозы: IPsum, CINS Army, Binary Defense [Block]' }
    ],

    _parseCategoryMeta: function(item) {
        var mode = 'Proxy';
        if (item.title.indexOf('[Direct]') !== -1) mode = 'Direct';
        else if (item.title.indexOf('[Block]') !== -1) mode = 'Block';

        var cleanTitle = item.title.replace(/\s*\[(Proxy|Direct|Block)\]\s*$/, '');
        var parts = cleanTitle.split(' — ');
        return {
            tag: item.tag,
            name: parts[0] || item.tag,
            desc: parts[1] || '',
            fullTitle: cleanTitle,
            mode: mode
        };
    },

    _getModePalette: function(mode) {
        if (mode === 'Direct') {
            return {
                bg: 'var(--cb-ok-bg, rgba(16, 185, 129, 0.14))',
                fg: 'var(--cb-ok-text, #166534)',
                border: 'var(--cb-ok-border, rgba(16, 185, 129, 0.35))'
            };
        }
        if (mode === 'Block') {
            return {
                bg: 'var(--cb-err-bg, rgba(239, 68, 68, 0.14))',
                fg: 'var(--cb-err-text, #991b1b)',
                border: 'var(--cb-err-border, rgba(239, 68, 68, 0.35))'
            };
        }
        return {
            bg: 'var(--cb-card-active-bg, rgba(56, 189, 248, 0.14))',
            fg: 'var(--cb-text-main, #0f172a)',
            border: 'var(--cb-card-active-border, rgba(56, 189, 248, 0.45))'
        };
    },

    createRulesetsOption: function(section, optionName, title, description) {
        var self = this;
        var catMap = {};
        this.categories.forEach(function(c) {
            catMap[c.tag] = c;
        });

        var RulesetsAutocompleteValue = form.Value.extend({
            cfgvalue: function(section_id) {
                var val = uci.get('cheburnet', section_id, this.option);
                if (Array.isArray(val)) {
                    return val.filter(Boolean);
                }
                if (typeof val === 'string' && val.trim() !== '') {
                    return val.trim().split(/\s+/);
                }
                return [];
            },

            formvalue: function(section_id) {
                var el = document.getElementById(this.cbid(section_id));
                if (el && Array.isArray(el._cbSelectedTags)) {
                    return el._cbSelectedTags.slice();
                }
                return this.cfgvalue(section_id);
            },

            write: function(section_id, formvalue) {
                var clean = [];
                if (Array.isArray(formvalue)) {
                    formvalue.forEach(function(tag) {
                        var t = String(tag || '').trim();
                        if (t && clean.indexOf(t) === -1) {
                            clean.push(t);
                        }
                    });
                }
                if (clean.length === 0) {
                    return uci.unset('cheburnet', section_id, this.option);
                }
                return uci.set('cheburnet', section_id, this.option, clean);
            },

            remove: function(section_id) {
                return uci.unset('cheburnet', section_id, this.option);
            },

            renderWidget: function(section_id, option_index, cfgvalue) {
                var selected = Array.isArray(cfgvalue) ? cfgvalue.slice() : [];
                var modeFilter = '';
                var activeIndex = -1;
                var isOpen = false;

                var root = E('div', {
                    'id': this.cbid(section_id),
                    'class': 'cb-ac-root',
                    'style': 'position: relative; width: 100%; min-width: 240px;'
                });
                root._cbSelectedTags = selected;

                var box = E('div', {
                    'class': 'cb-ac-box',
                    'style': 'display: flex; flex-wrap: wrap; align-items: center; gap: 5px; min-height: 36px; padding: 4px 8px; ' +
                             'border: 1px solid var(--cb-border, #cbd5e1); border-radius: 6px; ' +
                             'background: var(--cb-bg-surface, #f8fafc); color: var(--cb-text-main, #0f172a); cursor: text;'
                });

                var input = E('input', {
                    'type': 'text',
                    'placeholder': _('Поиск сервиса (youtube, gpt, discord, direct...)'),
                    'autocomplete': 'off',
                    'spellcheck': 'false',
                    'style': 'border: none !important; outline: none !important; box-shadow: none !important; ' +
                             'background: transparent !important; color: var(--cb-text-main, inherit) !important; ' +
                             'flex: 1; min-width: 150px; padding: 2px 4px; margin: 0; font-size: 12.5px;'
                });

                var dropdown = E('div', {
                    'class': 'cb-ac-dropdown',
                    'style': 'display: none; position: fixed; z-index: 9999; ' +
                             'background: var(--cb-bg-card, #ffffff); border: 1px solid var(--cb-border, #cbd5e1); ' +
                             'border-radius: 8px; box-shadow: 0 10px 28px rgba(0, 0, 0, 0.25); overflow: hidden;'
                });

                var toolbar = E('div', {
                    'style': 'display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px; ' +
                             'padding: 6px 10px; border-bottom: 1px solid var(--cb-border, #cbd5e1); ' +
                             'background: var(--cb-bg-surface, #f8fafc); font-size: 11.5px;'
                });

                var listEl = E('div', {
                    'style': 'max-height: 270px; overflow-y: auto;'
                });

                function syncState() {
                    root._cbSelectedTags = selected.slice();
                    root.dispatchEvent(new Event('change', { bubbles: true }));
                }

                function positionDropdown() {
                    if (!isOpen) return;
                    var rect = box.getBoundingClientRect();
                    var spaceBelow = window.innerHeight - rect.bottom;
                    var dropHeight = 320;
                    var width = Math.max(rect.width, 320);

                    if (rect.left + width > window.innerWidth - 12) {
                        dropdown.style.left = Math.max(12, window.innerWidth - width - 12) + 'px';
                    } else {
                        dropdown.style.left = rect.left + 'px';
                    }
                    dropdown.style.width = Math.min(width, window.innerWidth - 24) + 'px';

                    if (spaceBelow < dropHeight && rect.top > dropHeight) {
                        dropdown.style.top = 'auto';
                        dropdown.style.bottom = (window.innerHeight - rect.top + 4) + 'px';
                    } else {
                        dropdown.style.bottom = 'auto';
                        dropdown.style.top = (rect.bottom + 4) + 'px';
                    }
                }

                function getFiltered() {
                    var q = input.value.trim().toLowerCase();
                    return self.categories.filter(function(item) {
                        var meta = self._parseCategoryMeta(item);
                        if (modeFilter && meta.mode !== modeFilter) return false;
                        if (!q) return true;
                        return item.tag.toLowerCase().indexOf(q) !== -1 ||
                               item.title.toLowerCase().indexOf(q) !== -1;
                    });
                }

                function toggleTag(tag) {
                    var idx = selected.indexOf(tag);
                    if (idx === -1) {
                        selected.push(tag);
                    } else {
                        selected.splice(idx, 1);
                    }
                    input.value = '';
                    activeIndex = 0;
                    renderChips();
                    renderToolbar();
                    renderList();
                    positionDropdown();
                    syncState();
                    input.focus();
                }

                function renderChips() {
                    while (box.firstChild) box.removeChild(box.firstChild);

                    selected.forEach(function(tag) {
                        var raw = catMap[tag] || { tag: tag, title: tag + ' [Proxy]' };
                        var meta = self._parseCategoryMeta(raw);
                        var pal = self._getModePalette(meta.mode);

                        var delBtn = E('span', {
                            'style': 'margin-left: 6px; font-weight: 700; cursor: pointer; opacity: 0.8; line-height: 1;',
                            'title': _('Удалить ') + tag
                        }, '×');

                        delBtn.addEventListener('mousedown', function(ev) {
                            ev.preventDefault();
                            ev.stopPropagation();
                            selected = selected.filter(function(x) { return x !== tag; });
                            renderChips();
                            renderToolbar();
                            if (isOpen) {
                                renderList();
                                positionDropdown();
                            }
                            syncState();
                        });

                        var chip = E('span', {
                            'title': meta.fullTitle + ' (' + tag + ')',
                            'style': 'display: inline-flex; align-items: center; padding: 2px 8px; border-radius: 999px; ' +
                                     'font-size: 11.5px; font-weight: 600; white-space: nowrap; ' +
                                     'background: ' + pal.bg + '; color: ' + pal.fg + '; border: 1px solid ' + pal.border + ';'
                        }, [ meta.name, delBtn ]);

                        box.appendChild(chip);
                    });

                    box.appendChild(input);
                }

                function renderToolbar() {
                    while (toolbar.firstChild) toolbar.removeChild(toolbar.firstChild);

                    var pills = E('div', { 'style': 'display: flex; gap: 4px; flex-wrap: wrap;' });
                    [
                        { id: '',       label: _('Все') },
                        { id: 'Proxy',  label: 'Proxy' },
                        { id: 'Direct', label: 'Direct' },
                        { id: 'Block',  label: 'Block' }
                    ].forEach(function(tab) {
                        var active = (modeFilter === tab.id);
                        var btn = E('button', {
                            'type': 'button',
                            'class': 'cb-pill' + (active ? ' active' : ''),
                            'style': 'padding: 2px 8px; font-size: 11px;'
                        }, tab.label);

                        btn.addEventListener('mousedown', function(ev) {
                            ev.preventDefault();
                            modeFilter = tab.id;
                            activeIndex = 0;
                            renderToolbar();
                            renderList();
                            positionDropdown();
                        });
                        pills.appendChild(btn);
                    });

                    var countEl = E('span', {
                        'style': 'color: var(--cb-text-muted, #475569); font-size: 11px; font-weight: 600;'
                    }, _('Выбрано: ') + selected.length);

                    toolbar.appendChild(pills);
                    toolbar.appendChild(countEl);
                }

                function renderList() {
                    while (listEl.firstChild) listEl.removeChild(listEl.firstChild);
                    var items = getFiltered();

                    if (items.length === 0) {
                        listEl.appendChild(E('div', {
                            'style': 'padding: 12px; text-align: center; color: var(--cb-text-muted, #475569); font-size: 12.5px;'
                        }, _('Ничего не найдено')));
                        return;
                    }

                    items.forEach(function(item, idx) {
                        var meta = self._parseCategoryMeta(item);
                        var pal = self._getModePalette(meta.mode);
                        var isSel = selected.indexOf(item.tag) !== -1;
                        var isHi = (idx === activeIndex);

                        var row = E('div', {
                            'style': 'display: flex; align-items: center; justify-content: space-between; gap: 8px; ' +
                                     'padding: 7px 10px; cursor: pointer; border-bottom: 1px solid var(--cb-border, #cbd5e1); ' +
                                     (isHi ? 'background: var(--cb-table-hover, rgba(0,0,0,0.05));' : '') +
                                     (isSel ? 'background: var(--cb-card-active-bg, rgba(56,189,248,0.12));' : '')
                        });

                        var left = E('div', { 'style': 'display: flex; align-items: flex-start; gap: 7px; min-width: 0; flex: 1;' }, [
                            E('span', {
                                'style': 'width: 14px; flex-shrink: 0; font-weight: 700; color: var(--cb-ok-text, #166534);'
                            }, isSel ? '✓' : ''),
                            E('div', { 'style': 'min-width: 0; flex: 1;' }, [
                                E('div', { 'style': 'font-size: 12.5px; font-weight: 600; color: var(--cb-text-main, #0f172a);' }, [
                                    E('span', {}, meta.name),
                                    E('code', {
                                        'style': 'margin-left: 6px; font-size: 11px; padding: 1px 5px; border-radius: 4px; ' +
                                                 'background: var(--cb-badge-bg, #f1f5f9); border: 1px solid var(--cb-badge-border, #cbd5e1); ' +
                                                 'color: var(--cb-badge-text, #334155); font-weight: 500;'
                                    }, item.tag)
                                ]),
                                meta.desc ? E('div', {
                                    'style': 'font-size: 11px; color: var(--cb-text-muted, #475569); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; margin-top: 2px;'
                                }, meta.desc) : ''
                            ])
                        ]);

                        var badge = E('span', {
                            'style': 'flex-shrink: 0; font-size: 10px; font-weight: 700; padding: 2px 6px; border-radius: 4px; ' +
                                     'background: ' + pal.bg + '; color: ' + pal.fg + '; border: 1px solid ' + pal.border + ';'
                        }, meta.mode);

                        row.appendChild(left);
                        row.appendChild(badge);

                        row.addEventListener('mousedown', function(ev) {
                            ev.preventDefault();
                            toggleTag(item.tag);
                        });

                        row.addEventListener('mouseenter', function() {
                            activeIndex = idx;
                        });

                        listEl.appendChild(row);
                    });

                    if (activeIndex >= 0 && listEl.children[activeIndex] && listEl.children[activeIndex].scrollIntoView) {
                        listEl.children[activeIndex].scrollIntoView({ block: 'nearest' });
                    }
                }

                function openDropdown() {
                    if (!isOpen) {
                        isOpen = true;
                        document.body.appendChild(dropdown);
                        dropdown.style.display = 'block';
                        renderToolbar();
                        window.addEventListener('scroll', positionDropdown, true);
                        window.addEventListener('resize', positionDropdown);
                    }
                    renderList();
                    positionDropdown();
                }

                function closeDropdown() {
                    if (!isOpen) return;
                    isOpen = false;
                    activeIndex = -1;
                    dropdown.style.display = 'none';
                    window.removeEventListener('scroll', positionDropdown, true);
                    window.removeEventListener('resize', positionDropdown);
                    if (dropdown.parentNode) {
                        dropdown.parentNode.removeChild(dropdown);
                    }
                }

                box.addEventListener('click', function() {
                    input.focus();
                    openDropdown();
                });

                input.addEventListener('focus', openDropdown);
                input.addEventListener('input', function() {
                    activeIndex = 0;
                    openDropdown();
                });

                input.addEventListener('keydown', function(ev) {
                    var items = getFiltered();
                    if (ev.key === 'ArrowDown') {
                        ev.preventDefault();
                        if (!isOpen) openDropdown();
                        else if (items.length > 0) {
                            activeIndex = (activeIndex + 1) % items.length;
                            renderList();
                        }
                    } else if (ev.key === 'ArrowUp') {
                        ev.preventDefault();
                        if (!isOpen) openDropdown();
                        else if (items.length > 0) {
                            activeIndex = (activeIndex - 1 + items.length) % items.length;
                            renderList();
                        }
                    } else if (ev.key === 'Enter') {
                        ev.preventDefault();
                        if (isOpen && items[activeIndex]) {
                            toggleTag(items[activeIndex].tag);
                        }
                    } else if (ev.key === 'Backspace' && input.value === '' && selected.length > 0) {
                        selected.pop();
                        renderChips();
                        renderToolbar();
                        if (isOpen) {
                            renderList();
                            positionDropdown();
                        }
                        syncState();
                    } else if (ev.key === 'Escape') {
                        closeDropdown();
                    }
                });

                input.addEventListener('blur', function() {
                    setTimeout(closeDropdown, 150);
                });

                renderChips();
                dropdown.appendChild(toolbar);
                dropdown.appendChild(listEl);
                root.appendChild(box);
                return root;
            }
        });

        return section.option(RulesetsAutocompleteValue, optionName, title, description);
    }
});