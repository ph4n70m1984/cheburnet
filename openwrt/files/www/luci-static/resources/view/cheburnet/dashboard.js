'use strict';
'require view';
'require form';
'require uci';
'require ui';
'require network';
'require fs';
'require tools.widgets as widgets';

'require view.cheburnet.modules.constants as constants';
'require view.cheburnet.modules.nodes as nodesModule';
'require view.cheburnet.modules.telemetry as telemetryModule';
'require view.cheburnet.modules.learning as learningModule';

return view.extend({
    load: function() {
        var host = window.location.hostname;
        return Promise.all([
            network.getHostHints(),
            uci.load('cheburnet'),
            fetch('http://' + host + ':8088/api/v1/status')
                .then(function(r) { return r.ok ? r.json() : {}; })
                .catch(function() { return {}; })
        ]);
    },

    render: function(data) {
        var hosts = (data && data[0]) ? data[0] : {};
        var daemonStatus = (data && data[2]) ? data[2] : {};

        var currentVer = daemonStatus.version || uci.get('cheburnet', 'main', 'version') || '';
        var urlParams = new URLSearchParams(window.location.search);
        if (currentVer && urlParams.get('v') !== currentVer) {
            urlParams.set('v', currentVer);
            window.location.replace(window.location.pathname + '?' + urlParams.toString());
            return E('div', { 'style': 'padding: 16px;' }, _('Обновление интерфейса до версии ') + currentVer + '...');
        }

        var hasPublicSub = !!(daemonStatus.features && daemonStatus.features.public_sub);
        var hasAdaptiveProbe = !!(daemonStatus.features && daemonStatus.features.adaptive_probe);

        var m = new form.Map('cheburnet', _('Chebur.NET'),
            _('Управление прозрачным проксированием трафика на базе podkop-engine'));
        this.formMap = m;

        var styleId = 'cheburnet-theme-vars';
        if (!document.getElementById(styleId)) {
            var css = document.createElement('style');
            css.id = styleId;
            css.textContent = `
                :root {
                    --cb-bg-card: #ffffff;
                    --cb-bg-surface: #f8fafc;
                    --cb-border: #cbd5e1;
                    --cb-text-main: #0f172a;
                    --cb-text-muted: #475569;
                    --cb-text-accent: #0284c7;

                    --cb-badge-bg: #f1f5f9;
                    --cb-badge-border: #cbd5e1;
                    --cb-badge-text: #334155;

                    --cb-ok-bg: #f0fdf4;
                    --cb-ok-border: #86efac;
                    --cb-ok-text: #166534;

                    --cb-warn-bg: #fffbeb;
                    --cb-warn-border: #fcd34d;
                    --cb-warn-text: #92400e;

                    --cb-err-bg: #fef2f2;
                    --cb-err-border: #fca5a5;
                    --cb-err-text: #991b1b;

                    --cb-card-active-bg: #f0f9ff;
                    --cb-card-active-border: #7dd3fc;
                    --cb-table-hover: rgba(0, 0, 0, 0.04);
                }

                html[data-darkmode="true"],
                html[data-theme="dark"],
                html[data-bs-theme="dark"],
                body.dark,
                body.dark-mode,
                body[class*="dark"] {
                    --cb-bg-card: #1e2022 !important;
                    --cb-bg-surface: #2a2d30 !important;
                    --cb-border: rgba(255, 255, 255, 0.12) !important;
                    --cb-text-main: #f8fafc !important;
                    --cb-text-muted: #94a3b8 !important;
                    --cb-text-accent: #38bdf8 !important;

                    --cb-badge-bg: rgba(255, 255, 255, 0.06) !important;
                    --cb-badge-border: rgba(255, 255, 255, 0.14) !important;
                    --cb-badge-text: #cbd5e1 !important;

                    --cb-ok-bg: rgba(74, 222, 128, 0.12) !important;
                    --cb-ok-border: rgba(74, 222, 128, 0.35) !important;
                    --cb-ok-text: #4ade80 !important;

                    --cb-warn-bg: rgba(234, 179, 8, 0.15) !important;
                    --cb-warn-border: rgba(234, 179, 8, 0.45) !important;
                    --cb-warn-text: #fde047 !important;

                    --cb-err-bg: rgba(239, 68, 68, 0.15) !important;
                    --cb-err-border: rgba(239, 68, 68, 0.45) !important;
                    --cb-err-text: #f87171 !important;

                    --cb-card-active-bg: rgba(56, 189, 248, 0.12) !important;
                    --cb-card-active-border: rgba(56, 189, 248, 0.4) !important;
                    --cb-table-hover: rgba(255, 255, 255, 0.05) !important;
                }

                .cb-nav-bar {
                    display: flex;
                    align-items: center;
                    gap: 4px;
                    padding: 4px;
                    margin: 10px 0 14px 0;
                    background: var(--cb-bg-surface);
                    border: 1px solid var(--cb-border);
                    border-radius: 10px;
                    overflow-x: auto;
                    -webkit-overflow-scrolling: touch;
                    scrollbar-width: none;
                }
                .cb-nav-bar::-webkit-scrollbar {
                    display: none;
                }
                .cb-nav-btn {
                    flex: 1;
                    min-width: max-content;
                    display: inline-flex;
                    align-items: center;
                    justify-content: center;
                    gap: 5px;
                    padding: 7px 12px;
                    border: 1px solid transparent;
                    border-radius: 7px;
                    background: transparent;
                    color: var(--cb-text-muted);
                    font-size: 13px;
                    font-weight: 600;
                    cursor: pointer;
                    transition: all 0.16s ease;
                    white-space: nowrap;
                }
                .cb-nav-btn:hover {
                    color: var(--cb-text-main);
                    background: var(--cb-table-hover);
                }
                .cb-nav-btn.is-active {
                    background: var(--cb-bg-card);
                    color: var(--cb-text-main);
                    border-color: var(--cb-border);
                    box-shadow: 0 1px 3px rgba(0, 0, 0, 0.08);
                }
                .cb-nav-badge {
                    display: inline-flex;
                    align-items: center;
                    justify-content: center;
                    min-width: 17px;
                    height: 17px;
                    padding: 0 5px;
                    border-radius: 999px;
                    font-size: 10.5px;
                    font-weight: 700;
                    line-height: 1;
                    background: var(--cb-badge-bg);
                    border: 1px solid var(--cb-badge-border);
                    color: var(--cb-text-muted);
                }
                .cb-nav-btn.is-active .cb-nav-badge {
                    background: var(--cb-card-active-bg);
                    border-color: var(--cb-card-active-border);
                    color: var(--cb-text-accent);
                }

                .cb-section-card {
                    border: 1px solid var(--cb-border) !important;
                    border-radius: 10px !important;
                    background: var(--cb-bg-card) !important;
                    padding: 14px 16px !important;
                    margin-top: 12px !important;
                    box-shadow: 0 1px 3px rgba(0, 0, 0, 0.04) !important;
                }
                .cb-section-card > h2,
                .cb-section-card > h3,
                .cb-section-card > .cbi-section-title {
                    font-size: 14.5px !important;
                    font-weight: 700 !important;
                    color: var(--cb-text-main) !important;
                    margin: 0 0 12px 0 !important;
                    padding-bottom: 8px !important;
                    border-bottom: 1px solid var(--cb-border) !important;
                }
                .cb-section-hidden {
                    display: none !important;
                }

                .cb-control-panel {
                    display: flex;
                    flex-direction: row;
                    align-items: center;
                    justify-content: space-between;
                    flex-wrap: wrap;
                    gap: 10px;
                    margin: 0 0 12px 0;
                    padding: 12px 14px;
                    border: 1px solid var(--cb-border);
                    border-radius: 10px;
                    background: var(--cb-bg-card);
                    box-shadow: 0 1px 3px rgba(0, 0, 0, 0.04);
                }
                .cb-control-title {
                    font-weight: 700;
                    color: var(--cb-text-main);
                    display: flex;
                    align-items: center;
                    gap: 8px;
                    font-size: 13.5px;
                }
                .cb-control-buttons {
                    display: flex;
                    align-items: center;
                    flex-wrap: wrap;
                    gap: 8px;
                }
                .cb-btn {
                    display: inline-flex;
                    align-items: center;
                    justify-content: center;
                    gap: 6px;
                    padding: 6px 12px;
                    border-radius: 7px;
                    font-size: 12.5px;
                    font-weight: 600;
                    cursor: pointer;
                    transition: all 0.16s ease;
                    border: 1px solid transparent;
                    text-decoration: none;
                    white-space: nowrap;
                }
                .cb-btn:disabled {
                    opacity: 0.6;
                    cursor: not-allowed;
                }
                .cb-btn-start {
                    background: var(--cb-ok-bg);
                    color: var(--cb-ok-text);
                    border-color: var(--cb-ok-border);
                }
                .cb-btn-start:hover {
                    filter: brightness(1.06);
                }
                .cb-btn-stop {
                    background: var(--cb-err-bg);
                    color: var(--cb-err-text);
                    border-color: var(--cb-err-border);
                }
                .cb-btn-stop:hover {
                    filter: brightness(1.06);
                }
                .cb-btn-restart {
                    background: var(--cb-badge-bg);
                    color: var(--cb-text-main);
                    border-color: var(--cb-badge-border);
                }
                .cb-btn-restart:hover {
                    background: var(--cb-card-active-bg);
                    border-color: var(--cb-card-active-border);
                }
                .cb-btn-sub {
                    background: var(--cb-card-active-bg);
                    color: var(--cb-text-accent);
                    border-color: var(--cb-card-active-border);
                }
                .cb-btn-sub:hover {
                    filter: brightness(1.06);
                }

                .cb-kpi-grid {
                    display: grid;
                    grid-template-columns: repeat(4, minmax(0, 1fr));
                    gap: 8px;
                    margin-bottom: 12px;
                }
                .cb-kpi-card {
                    background: var(--cb-badge-bg);
                    border: 1px solid var(--cb-badge-border);
                    border-radius: 8px;
                    padding: 8px 12px;
                    display: flex;
                    align-items: center;
                    justify-content: space-between;
                    gap: 6px;
                    min-width: 0;
                }
                .cb-kpi-label {
                    color: var(--cb-text-muted);
                    font-size: 12px;
                    white-space: nowrap;
                }
                .cb-kpi-value {
                    font-weight: 700;
                    font-size: 12.5px;
                    white-space: nowrap;
                    overflow: hidden;
                    text-overflow: ellipsis;
                }

                .cb-active-card {
                    margin-bottom: 12px;
                    padding: 11px 14px;
                    border-radius: 8px;
                    background: var(--cb-card-active-bg);
                    border: 1px solid var(--cb-card-active-border);
                    display: flex;
                    justify-content: space-between;
                    align-items: center;
                    gap: 12px;
                }
                .cb-active-left {
                    display: flex;
                    flex-direction: column;
                    gap: 4px;
                    min-width: 0;
                    flex: 1;
                }
                .cb-active-top {
                    display: flex;
                    align-items: center;
                    gap: 8px;
                    min-width: 0;
                }
                .cb-active-pill {
                    font-size: 10px;
                    text-transform: uppercase;
                    font-weight: 700;
                    letter-spacing: 0.03em;
                    color: var(--cb-text-accent);
                    background: var(--cb-badge-bg);
                    border: 1px solid var(--cb-border);
                    padding: 2px 7px;
                    border-radius: 4px;
                    white-space: nowrap;
                    flex-shrink: 0;
                }
                .cb-active-name {
                    font-weight: 700;
                    font-size: 13.5px;
                    color: var(--cb-text-main);
                    overflow: hidden;
                    text-overflow: ellipsis;
                    white-space: nowrap;
                }
                .cb-active-sub {
                    font-size: 11.5px;
                    color: var(--cb-text-muted);
                    overflow: hidden;
                    text-overflow: ellipsis;
                    white-space: nowrap;
                }
                .cb-active-right {
                    display: flex;
                    align-items: center;
                    gap: 10px;
                    flex-shrink: 0;
                    white-space: nowrap;
                }

                .cb-details {
                    border: 1px solid var(--cb-border) !important;
                    border-radius: 8px !important;
                    background: var(--cb-bg-card) !important;
                    padding: 8px 12px !important;
                    margin-top: 10px !important;
                }
                .cb-details > summary {
                    color: var(--cb-text-main) !important;
                    cursor: pointer !important;
                    user-select: none !important;
                    font-size: 13.5px !important;
                    font-weight: 600 !important;
                    padding: 5px 2px !important;
                    outline: none !important;
                    list-style: none !important;
                    display: flex !important;
                    align-items: center !important;
                    justify-content: space-between !important;
                    gap: 8px !important;
                }
                .cb-details > summary::-webkit-details-marker {
                    display: none !important;
                }
                .cb-details > summary::after {
                    content: '▸';
                    font-size: 13px;
                    color: var(--cb-text-muted);
                    transition: transform 0.18s ease;
                    flex-shrink: 0;
                }
                .cb-details[open] > summary::after {
                    transform: rotate(90deg);
                }

                .cb-auto-card {
                    display: flex;
                    align-items: center;
                    justify-content: space-between;
                    gap: 10px;
                    padding: 10px 12px;
                    margin-bottom: 8px;
                    border-radius: 7px;
                    border: 1px solid var(--cb-border);
                    background: var(--cb-bg-surface);
                    cursor: pointer;
                    transition: all 0.15s ease;
                }
                .cb-auto-card:hover {
                    border-color: var(--cb-card-active-border);
                }
                .cb-auto-card.is-active {
                    background: var(--cb-card-active-bg);
                    border-color: var(--cb-card-active-border);
                    box-shadow: inset 3px 0 0 0 #38bdf8;
                }

                .cb-nodes-toolbar {
                    display: flex;
                    align-items: center;
                    justify-content: space-between;
                    flex-wrap: wrap;
                    gap: 8px;
                    margin: 10px 0;
                }
                .cb-nodes-search {
                    flex: 1;
                    min-width: 180px;
                    padding: 6px 10px !important;
                    border-radius: 6px !important;
                    border: 1px solid var(--cb-border) !important;
                    background: var(--cb-bg-surface) !important;
                    color: var(--cb-text-main) !important;
                    font-size: 12.5px !important;
                }
                .cb-filter-pills {
                    display: flex;
                    align-items: center;
                    gap: 6px;
                    flex-wrap: wrap;
                }
                .cb-pill {
                    padding: 4px 10px;
                    border-radius: 999px;
                    font-size: 11.5px;
                    font-weight: 600;
                    cursor: pointer;
                    border: 1px solid var(--cb-border);
                    background: var(--cb-bg-surface);
                    color: var(--cb-text-muted);
                    transition: all 0.15s ease;
                }
                .cb-pill:disabled {
                    opacity: 0.6;
                    cursor: not-allowed;
                }
                .cb-pill.active {
                    background: var(--cb-card-active-bg);
                    border-color: var(--cb-card-active-border);
                    color: var(--cb-text-main);
                }
                .cb-pill-ping {
                    border-color: var(--cb-card-active-border);
                    color: var(--cb-text-accent);
                }

                .cb-node-list {
                    display: flex;
                    flex-direction: column;
                    max-height: 430px;
                    overflow-y: auto;
                    border: 1px solid var(--cb-border);
                    border-radius: 7px;
                    background: var(--cb-bg-card);
                }
                .cb-node-item {
                    display: flex;
                    align-items: center;
                    justify-content: space-between;
                    gap: 10px;
                    padding: 9px 12px;
                    border-bottom: 1px solid var(--cb-border);
                    cursor: pointer;
                    transition: background 0.14s ease;
                }
                .cb-node-item:last-child {
                    border-bottom: none;
                }
                .cb-node-item:hover {
                    background: var(--cb-table-hover);
                }
                .cb-node-item.is-active {
                    background: var(--cb-card-active-bg);
                    box-shadow: inset 3px 0 0 0 #38bdf8;
                }
                .cb-node-main {
                    display: flex;
                    flex-direction: column;
                    gap: 3px;
                    min-width: 0;
                    flex: 1;
                }
                .cb-node-title-wrap {
                    display: flex;
                    align-items: center;
                    gap: 6px;
                    min-width: 0;
                }
                .cb-node-title {
                    font-size: 13px;
                    font-weight: 600;
                    color: var(--cb-text-main);
                    overflow: hidden;
                    text-overflow: ellipsis;
                    white-space: nowrap;
                }
                .active-node-badge {
                    font-size: 9.5px;
                    font-weight: 700;
                    padding: 1px 6px;
                    border-radius: 4px;
                    background: #0284c7;
                    color: #ffffff;
                    white-space: nowrap;
                    flex-shrink: 0;
                }
                .cb-node-meta {
                    display: flex;
                    align-items: center;
                    gap: 6px;
                    font-size: 11.5px;
                    color: var(--cb-text-muted);
                    white-space: nowrap;
                }
                .cb-node-lat {
                    font-family: monospace;
                    font-size: 12.5px;
                    font-weight: 700;
                    color: var(--cb-text-main);
                    white-space: nowrap;
                    flex-shrink: 0;
                }

                .cb-section-card .cbi-tabmenu {
                    display: flex !important;
                    flex-wrap: nowrap !important;
                    overflow-x: auto !important;
                    -webkit-overflow-scrolling: touch;
                    scrollbar-width: none;
                    gap: 4px;
                    border-bottom: 1px solid var(--cb-border) !important;
                    margin-bottom: 14px !important;
                }
                .cb-section-card .cbi-tabmenu::-webkit-scrollbar {
                    display: none;
                }
                .cb-section-card .cbi-tabmenu > li {
                    flex-shrink: 0 !important;
                    white-space: nowrap !important;
                }
                .cb-section-card .cbi-tabmenu > li > a {
                    color: var(--cb-text-muted) !important;
                    padding: 6px 10px !important;
                    font-size: 12.5px !important;
                }
                .cb-section-card .cbi-tabmenu > li.cbi-tab > a {
                    color: var(--cb-text-accent) !important;
                    font-weight: 700 !important;
                    border-bottom: 2px solid var(--cb-text-accent) !important;
                }
                .cb-section-card input[type="text"],
                .cb-section-card input[type="password"],
                .cb-section-card select,
                .cb-section-card textarea,
                .cb-section-card .cbi-dynlist {
                    background-color: var(--cb-bg-surface) !important;
                    border: 1px solid var(--cb-border) !important;
                    color: var(--cb-text-main) !important;
                    border-radius: 5px !important;
                }
                .cb-section-card .cbi-dynlist > .item {
                    background: var(--cb-badge-bg) !important;
                    border: 1px solid var(--cb-badge-border) !important;
                    color: var(--cb-text-main) !important;
                }

                .cb-link-box {
                    font-family: monospace;
                    padding: 8px 12px;
                    border: 1px solid var(--cb-border);
                    border-radius: 6px;
                    background: var(--cb-bg-surface);
                    color: var(--cb-text-main);
                    word-break: break-all;
                    user-select: all;
                }

                @media (max-width: 640px) {
                    .cb-nav-bar {
                        gap: 2px;
                        padding: 3px;
                    }
                    .cb-nav-btn {
                        padding: 6px 7px;
                        font-size: 11px;
                        gap: 3px;
                    }
                    .cb-nav-badge {
                        padding: 0 4px;
                        height: 15px;
                        font-size: 9.5px;
                    }
                    .cb-kpi-grid {
                        grid-template-columns: repeat(2, minmax(0, 1fr));
                    }
                    .cb-control-panel {
                        flex-direction: column;
                        align-items: stretch;
                    }
                    .cb-control-buttons {
                        display: grid;
                        grid-template-columns: repeat(2, 1fr);
                        gap: 6px;
                    }
                    .cb-btn {
                        padding: 7px 6px;
                        font-size: 12px;
                    }
                    .cb-active-card {
                        flex-direction: column;
                        align-items: flex-start;
                        gap: 8px;
                    }
                    .cb-active-right {
                        width: 100%;
                        justify-content: space-between;
                        padding-top: 6px;
                        border-top: 1px solid var(--cb-border);
                    }
                    .cbi-page-actions {
                        position: sticky;
                        bottom: 0;
                        z-index: 40;
                        background: var(--cb-bg-card);
                        border-top: 1px solid var(--cb-border);
                        padding: 8px 10px !important;
                        margin: 12px -10px -10px -10px !important;
                    }
                }
            `;
            document.head.appendChild(css);
        }

        function setupMultiLineOption(opt, placeholder) {
            opt.rows = 8;
            opt.wrap = 'off';
            if (placeholder) {
                opt.placeholder = placeholder;
            }

            opt.cfgvalue = function(section_id) {
                var val = uci.get('cheburnet', section_id, this.option);
                var items = [];

                if (Array.isArray(val)) {
                    val.forEach(function(entry) {
                        if (typeof entry === 'string') {
                            entry.split(/[,\s]+/).forEach(function(d) {
                                var trimmed = d.trim();
                                if (trimmed && items.indexOf(trimmed) === -1) {
                                    items.push(trimmed);
                                }
                            });
                        }
                    });
                } else if (typeof val === 'string') {
                    val.split(/[,\s]+/).forEach(function(d) {
                        var trimmed = d.trim();
                        if (trimmed && items.indexOf(trimmed) === -1) {
                            items.push(trimmed);
                        }
                    });
                }
                return items.join('\n');
            };

            opt.write = function(section_id, formvalue) {
                var raw = formvalue || '';
                var tokens = raw.split(/[\r\n,\s]+/);
                var cleanList = [];

                tokens.forEach(function(token) {
                    var trimmed = token.trim();
                    if (trimmed.length > 0 && cleanList.indexOf(trimmed) === -1) {
                        cleanList.push(trimmed);
                    }
                });

                return uci.set('cheburnet', section_id, this.option, cleanList);
            };
        }

        window.cheburUpdateTabBadges = function() {
            var subsCount = (uci.sections('cheburnet', 'subscription') || []).filter(function(s) {
                return s.enabled !== '0';
            }).length;
            var routesCount = (uci.sections('cheburnet', 'route_policy') || []).filter(function(r) {
                return r.enabled !== '0';
            }).length;
            var clientsCount = (uci.sections('cheburnet', 'client_rule') || []).filter(function(c) {
                return c.enabled !== '0';
            }).length;
            var groupsCount = (uci.sections('cheburnet', 'node_group') || []).filter(function(g) {
                return g.enabled !== '0';
            }).length;

            var totalNodesEl = document.getElementById('total-nodes');
            var nodesCount = totalNodesEl ? (parseInt(totalNodesEl.textContent, 10) || 0) : 0;

            var badgeMap = {
                'overview': nodesCount > 0 ? String(nodesCount) : '',
                'subs':     subsCount > 0 ? String(subsCount) : '',
                'routing':  routesCount > 0 ? String(routesCount) : '',
                'clients':  (clientsCount + groupsCount) > 0 ? String(clientsCount + groupsCount) : ''
            };

            Object.keys(badgeMap).forEach(function(tabId) {
                var badgeEl = document.getElementById('cb-tab-badge-' + tabId);
                if (!badgeEl) return;
                var nextVal = badgeMap[tabId];
                if (nextVal) {
                    if (badgeEl.textContent !== nextVal) badgeEl.textContent = nextVal;
                    if (badgeEl.style.display !== 'inline-flex') badgeEl.style.display = 'inline-flex';
                } else {
                    if (badgeEl.textContent !== '') badgeEl.textContent = '';
                    if (badgeEl.style.display !== 'none') badgeEl.style.display = 'none';
                }
            });
        };

        window.cheburRefreshDashboardUI = function() {
            if (nodesModule && typeof nodesModule.refreshNodes === 'function') {
                nodesModule.refreshNodes();
            } else if (nodesModule && typeof nodesModule.loadNodes === 'function') {
                nodesModule.loadNodes();
            }
            if (telemetryModule && typeof telemetryModule.refreshStatus === 'function') {
                telemetryModule.refreshStatus();
            }
            if (typeof window.cheburUpdateTabBadges === 'function') {
                window.cheburUpdateTabBadges();
            }
            window.dispatchEvent(new CustomEvent('cheburnet:reloaded'));
        };

        window.cheburRefreshSubscriptions = function(btnEl) {
            var host = window.location.hostname;
            var proto = (window.location.protocol === 'https:') ? 'https:' : 'http:';
            var apiToken = uci.get('cheburnet', 'main', 'api_token') || '';
            var headers = { 'Content-Type': 'application/json' };
            if (apiToken) {
                headers['X-API-Token'] = apiToken;
            }

            if (btnEl) btnEl.disabled = true;
            ui.showIndicator('chebur-sub-refresh', _('Обновление подписок и перезагрузка ядра...'));

            fetch(proto + '//' + host + ':8088/api/v1/subscriptions/update', {
                method: 'POST',
                headers: headers
            })
            .then(function(r) {
                if (!r.ok) {
                    return r.json().catch(function() { return {}; }).then(function(errBody) {
                        throw new Error(errBody.error || ('HTTP ' + r.status));
                    });
                }
                return r.json().catch(function() { return {}; });
            })
            .then(function(res) {
                setTimeout(function() {
                    ui.hideIndicator('chebur-sub-refresh');
                    if (btnEl) btnEl.disabled = false;
                    var countInfo = (res && res.total_nodes !== undefined)
                        ? (' (' + _('узлов: ') + res.total_nodes + ')')
                        : '';
                    ui.addNotification(null, E('p', {}, _('Подписки обновлены') + countInfo), 'info');
                    window.cheburRefreshDashboardUI();
                }, 800);
            })
            .catch(function(err) {
                ui.hideIndicator('chebur-sub-refresh');
                if (btnEl) btnEl.disabled = false;
                ui.addNotification(null, E('p', {}, _('Ошибка обновления подписок: ') + err.message), 'error');
            });
        };
        window.cheburManageService = function(action) {
            var labels = {
                'start': _('Запуск службы...'),
                'stop': _('Остановка службы...'),
                'restart': _('Перезапуск службы...')
            };
            var doneLabels = {
                'start': _('Служба Chebur.NET запущена'),
                'stop': _('Служба Chebur.NET остановлена'),
                'restart': _('Служба Chebur.NET перезапущена')
            };

            ui.showIndicator('chebur-service-mgr', labels[action] || _('Выполнение...'));

            fs.exec('/etc/init.d/cheburnet', [action])
                .then(function() {
                    setTimeout(function() {
                        ui.hideIndicator('chebur-service-mgr');
                        ui.addNotification(null, E('p', {}, doneLabels[action] || _('Команда выполнена')), 'info');
                        window.cheburRefreshDashboardUI();
                    }, 1200);
                })
                .catch(function(err) {
                    ui.hideIndicator('chebur-service-mgr');
                    ui.addNotification(null, E('p', {}, _('Ошибка управления службой: ') + err.message), 'error');
                });
        };

        window.cheburCheckUpdates = function(e) {
            if (e) e.preventDefault();
            var statusDiv = document.getElementById('ws-update-status');
            if (statusDiv) {
                statusDiv.innerHTML = '<span style="color:var(--cb-warn-text);">' + _('Выполняется проверка GitHub и пакетов...') + '</span>';
            }

            var host = window.location.hostname;
            var apiToken = uci.get('cheburnet', 'main', 'api_token') || '';
            var headers = {};
            if (apiToken) {
                headers['X-API-Token'] = apiToken;
            }

            fetch('http://' + host + ':8088/api/v1/updates/check', { headers: headers })
                .then(function(r) {
                    if (!r.ok) throw new Error('HTTP ' + r.status);
                    return r.json();
                })
                .then(function(data) {
                    if (telemetryModule && typeof telemetryModule.renderUpdateReport === 'function') {
                        telemetryModule.renderUpdateReport(data);
                    }
                    if (telemetryModule && typeof telemetryModule.showUpdateNotification === 'function') {
                        telemetryModule.showUpdateNotification(data);
                    }
                })
                .catch(function(err) {
                    if (statusDiv) {
                        statusDiv.innerHTML = '<span style="color:var(--cb-err-text);">' + _('Ошибка проверки обновлений: ') + err.message + '</span>';
                    }
                });
        };

        window.cheburPerformUpgrade = function(e) {
            if (e) e.preventDefault();
            var statusDiv = document.getElementById('ws-update-status');
            var btnUpgrade = document.getElementById('ws-btn-upgrade');
            if (statusDiv) {
                statusDiv.innerHTML = '<span style="color:var(--cb-text-accent);">' + _('Скачивание и установка обновления без перезагрузки роутера...') + '</span>';
            }
            if (btnUpgrade) {
                btnUpgrade.style.display = 'none';
            }

            var host = window.location.hostname;
            var apiToken = uci.get('cheburnet', 'main', 'api_token') || '';
            var headers = { 'Content-Type': 'application/json' };
            if (apiToken) {
                headers['X-API-Token'] = apiToken;
            }

            fetch('http://' + host + ':8088/api/v1/updates/upgrade', {
                method: 'POST',
                headers: headers,
                body: JSON.stringify({ target: 'all' })
            })
            .then(function(r) { return r.json(); })
            .then(function(data) {
                if (data && data.error) {
                    if (statusDiv) {
                        statusDiv.innerHTML = '<span style="color:var(--cb-err-text);">✖ ' + _('Сбой: ') + data.error + '</span>';
                    }
                    if (btnUpgrade) {
                        btnUpgrade.style.display = 'inline-block';
                    }
                    ui.addNotification(null, E('p', {}, _('Ошибка обновления: ') + data.error), 'error');
                    return;
                }

                var attempts = 0;
                var maxAttempts = 45;
                var pollTimer = setInterval(function() {
                    attempts++;
                    fetch('http://' + host + ':8088/api/v1/updates/check', {
                        headers: apiToken ? { 'X-API-Token': apiToken } : {}
                    })
                    .then(function(r) { return r.ok ? r.json() : null; })
                    .then(function(rep) {
                        if (!rep) return;
                        var stillHasUpdates = !!(rep.cheburnet && rep.cheburnet.has_update) || !!(rep.sing_box && rep.sing_box.installed && rep.sing_box.has_update);
                        if (!stillHasUpdates || attempts >= maxAttempts) {
                            clearInterval(pollTimer);
                            if (telemetryModule && typeof telemetryModule.showUpdateNotification === 'function') {
                                telemetryModule.showUpdateNotification(rep);
                            }
                            if (telemetryModule && typeof telemetryModule.renderUpdateReport === 'function') {
                                telemetryModule.renderUpdateReport(rep);
                            }
                            if (statusDiv && !stillHasUpdates) {
                                statusDiv.innerHTML = '<span style="color:var(--cb-ok-text);">✔ ' + _('Обновление успешно установлено без перезагрузки!') + '</span>';
                            }
                            ui.addNotification(null, E('p', {}, _('Обновление Chebur.NET и ядра завершено без перезагрузки')), 'info');
                            window.cheburRefreshDashboardUI();
                        }
                    })
                    .catch(function() {
                    });
                }, 2000);
            })
            .catch(function(err) {
                if (statusDiv) {
                    statusDiv.innerHTML = '<span style="color:var(--cb-err-text);">✖ ' + _('Сетевая ошибка: ') + err + '</span>';
                }
                if (btnUpgrade) {
                    btnUpgrade.style.display = 'inline-block';
                }
            });
        };

        window.cheburGenSubToken = function() {
            var chars = '0123456789abcdef';
            var token = '';
            for (var i = 0; i < 32; i++) {
                token += chars.charAt(Math.floor(Math.random() * chars.length));
            }
            var input = document.getElementById('cb-sub-token-input');
            if (input) {
                input.value = token;
                input.dispatchEvent(new Event('input', { bubbles: true }));
                input.dispatchEvent(new Event('change', { bubbles: true }));
                input.dispatchEvent(new Event('blur', { bubbles: true }));
            }
            window.cheburUpdateSubLinkPreview();
        };

        window.cheburGenClashSecret = function() {
            var chars = '0123456789abcdef';
            var secret = '';
            for (var i = 0; i < 32; i++) {
                secret += chars.charAt(Math.floor(Math.random() * chars.length));
            }
            var input = document.getElementById('cb-clash-secret-input');
            if (input) {
                input.value = secret;
                input.type = 'text';
                var toggleBtn = document.getElementById('cb-clash-secret-toggle');
                if (toggleBtn) toggleBtn.textContent = '🙈';

                input.dispatchEvent(new Event('input', { bubbles: true }));
                input.dispatchEvent(new Event('change', { bubbles: true }));
                input.dispatchEvent(new Event('blur', { bubbles: true }));
            }
        };

        window.cheburToggleClashSecret = function() {
            var input = document.getElementById('cb-clash-secret-input');
            var toggleBtn = document.getElementById('cb-clash-secret-toggle');
            if (!input) return;

            if (input.type === 'password') {
                input.type = 'text';
                if (toggleBtn) toggleBtn.textContent = '🙈';
            } else {
                input.type = 'password';
                if (toggleBtn) toggleBtn.textContent = '👁';
            }
        };

        window.cheburCopyClashSecret = function() {
            var input = document.getElementById('cb-clash-secret-input');
            if (input && input.value) {
                navigator.clipboard.writeText(input.value.trim()).then(function() {
                    ui.addNotification(null, E('p', {}, _('Секрет Clash API скопирован в буфер обмена!')), 'info');
                });
            } else {
                ui.addNotification(null, E('p', {}, _('Секрет пуст')), 'warning');
            }
        };

        window.cheburCopySubLink = function() {
            var box = document.getElementById('cb-sub-link-text');
            if (box && box.innerText && !box.innerText.startsWith('(')) {
                navigator.clipboard.writeText(box.innerText).then(function() {
                    ui.addNotification(null, E('p', {}, _('Ссылка подписки скопирована в буфер обмена!')), 'info');
                });
            }
        };

        window.cheburUpdateSubLinkPreview = function() {
            var linkBox = document.getElementById('cb-sub-link-text');
            if (!linkBox) return;

            var tokenInput = document.getElementById('cb-sub-token-input');
            var portInput = document.getElementById('cb-sub-port-input');

            var token = (tokenInput && tokenInput.value) ? tokenInput.value.trim() : '';
            var port = (portInput && portInput.value) ? portInput.value.trim() : '';

            if (!token) {
                token = uci.get('cheburnet', 'main', 'public_sub_token') || '';
                if (!port) port = uci.get('cheburnet', 'main', 'public_sub_port') || '9443';
            }

            if (!port) port = '9443';

            var host = window.location.hostname;
            if (token) {
                linkBox.innerText = 'http://' + host + ':' + port + '/sub/' + token;
            } else {
                linkBox.innerText = _('(Сгенерируйте токен для формирования ссылки)');
            }
        };

        var uciGroups = uci.sections('cheburnet', 'node_group') || [];

        // --- 1. СЕКЦИЯ СТАТУСА, ТЕЛЕМЕТРИИ И DOMAIN LEARNING ---
        var statusSec = m.section(form.NamedSection, 'telemetry', 'cheburnet', _('Состояние, диагностика и телеметрия'));
        statusSec.anonymous = true;
        statusSec.render = function() {
            var controlPanel = E('div', { 'class': 'cb-control-panel' }, [
                E('div', { 'class': 'cb-control-title' }, [
                    E('span', { 'style': 'font-size: 15px;' }, '⚙'),
                    E('span', {}, _('Управление демоном Chebur.NET'))
                ]),
                E('div', { 'class': 'cb-control-buttons' }, [
                    E('button', {
                        'class': 'cb-btn cb-btn-start',
                        'type': 'button',
                        'click': function() { window.cheburManageService('start'); }
                    }, [ E('span', {}, '▶'), _('Запустить') ]),
                    E('button', {
                        'class': 'cb-btn cb-btn-stop',
                        'type': 'button',
                        'click': function() { window.cheburManageService('stop'); }
                    }, [ E('span', {}, '■'), _('Остановить') ]),
                    E('button', {
                        'class': 'cb-btn cb-btn-restart',
                        'type': 'button',
                        'click': function() { window.cheburManageService('restart'); }
                    }, [ E('span', {}, '⟳'), _('Перезапустить') ]),
                    E('button', {
                        'class': 'cb-btn cb-btn-sub',
                        'type': 'button',
                        'title': _('Принудительно скачать актуальные списки серверов по ссылкам подписок'),
                        'click': function() { window.cheburRefreshSubscriptions(this); }
                    }, [ E('span', {}, '↻'), _('Подписки') ])
                ])
            ]);

            var telemetryNode = telemetryModule.createTelemetrySection(nodesModule);
            var learningNode = learningModule.createLearningSection();

            return E('div', {}, [ controlPanel, telemetryNode, learningNode ]);
        };

        // --- 2. СЕКЦИЯ ОСНОВНЫХ НАСТРОЕК (MAIN) ---
        var s = m.section(form.NamedSection, 'main', 'cheburnet', _('Параметры маршрутизации, сети и ядра'));
        s.anonymous = true;
        s.addremove = false;

        s.tab('general', _('Прокси'));
        s.tab('sentinel', _('Анти-LTE / Sentinel'));
        s.tab('routing_rules', _('Списки правил'));
        s.tab('dns_settings', _('DNS и сеть'));

        if (hasPublicSub) {
            s.tab('public_sub', _('Подписка (Happ)'));
        }

        s.tab('updates', _('Обновления'));

        var o = s.taboption('general', form.ListValue, 'routing_mode', _('Режим маршрутизации'));
        o.value('rules', _('По спискам (Избирательный обход)'));
        o.value('global', _('Весь трафик (Полный туннель / Global VPN)'));
        o.default = 'rules';

        o = s.taboption('general', form.ListValue, 'config_type', _('Тип конфигурации'));
        o.value('urltest', 'URLTest (Автовыбор по задержке)');
        o.value('manual', 'Manual (Ручной выбор ноды)');
        if (hasAdaptiveProbe) {
            o.value('adaptive', _('Adaptive (Автовыбор Jitter + Скорость)'));
        }
        o.default = 'urltest';

        o = s.taboption('general', form.ListValue, 'adaptive_interval', _('Интервал адаптивного замера'));
        o.depends('config_type', 'adaptive');
        o.value('1m', _('Каждую минуту (1 мин)'));
        o.value('3m', _('Каждые 3 минуты (3 мин)'));
        o.value('5m', _('Каждые 5 минут (5 мин)'));
        o.value('10m', _('Каждые 10 минут (10 мин)'));
        o.default = '3m';

        o = s.taboption('general', form.ListValue, 'source_mode', _('Источник серверов'));
        o.value('subscription', _('По ссылкам подписок (URL)'));
        o.value('manual', _('Прямой ввод ссылок (vless://, hy2:// и др.)'));
        o.default = 'subscription';

        o = s.taboption('general', form.DynamicList, 'manual_nodes', _('Строки прокси для URLTest'));
        o.depends('source_mode', 'manual');
        o.placeholder = 'vless://... или hysteria2://...';

        o = s.taboption('general', form.ListValue, 'urltest_interval', _('Интервал проверки URLTest'));
        o.depends('config_type', 'urltest');
        o.value('1m', _('Каждую минуту'));
        o.value('3m', _('Каждые 3 минуты'));
        o.value('5m', _('Каждые 5 минут'));
        o.default = '3m';

        o = s.taboption('general', form.Value, 'urltest_tolerance', _('URLTest допустимое отклонение'));
        o.depends('config_type', 'urltest');
        o.datatype = 'uinteger';
        o.default = '50';

        o = s.taboption('general', form.Value, 'urltest_url', _('URLTest ссылка для проверки'));
        o.depends('config_type', 'urltest');
        o.value('http://cp.cloudflare.com/generate_204', 'Cloudflare 204');
        o.value('https://www.gstatic.com/generate_204', 'Google 204');
        o.default = 'http://cp.cloudflare.com/generate_204';

        o = s.taboption('general', form.Flag, 'auto_hwid', _('Автоматический HWID (MAC-bound)'));
        o.default = '1';
        o.rmempty = false;

        o = s.taboption('general', form.Value, 'custom_hwid', _('Глобальный кастомный HWID (опционально)'));
        o.depends('auto_hwid', '0');

        o = s.taboption('general', form.Value, 'clash_api_secret', _('Секрет для Clash API (podkop-engine)'));
        o.description = _('Опциональный Bearer-токен для защиты контроллера 127.0.0.1:9090. Оставьте пустым для доступа без пароля.');
        o.password = true;
        o.placeholder = 'Оставьте пустым или сгенерируйте токен';
        var origClashSecretRender = o.render;
        o.render = function() {
            return Promise.resolve(origClashSecretRender.apply(this, arguments)).then(function(node) {
                var input = node.querySelector('input');
                if (input && input.parentNode) {
                    input.id = 'cb-clash-secret-input';

                    var toggleBtn = E('button', {
                        'id': 'cb-clash-secret-toggle',
                        'class': 'btn cbi-button-neutral',
                        'type': 'button',
                        'title': _('Показать / Скрыть пароль'),
                        'style': 'margin-left: 6px; padding: 4px 10px; font-size: 13px;',
                        'click': window.cheburToggleClashSecret
                    }, '👁');

                    var copyBtn = E('button', {
                        'class': 'btn cbi-button-neutral',
                        'type': 'button',
                        'title': _('Копировать секрет'),
                        'style': 'margin-left: 6px; padding: 4px 10px; font-size: 13px;',
                        'click': window.cheburCopyClashSecret
                    }, '📋');

                    var genBtn = E('button', {
                        'class': 'btn cbi-button-action',
                        'type': 'button',
                        'style': 'margin-left: 6px; white-space: nowrap;',
                        'click': window.cheburGenClashSecret
                    }, [ E('span', {}, '🔑 '), _('Сгенерировать') ]);

                    input.parentNode.appendChild(toggleBtn);
                    input.parentNode.appendChild(copyBtn);
                    input.parentNode.appendChild(genBtn);
                }
                return node;
            });
        };

        // --- ВКЛАДКА ЗАЩИТЫ ОТ ГЛУШЕНИЯ И БЕЛЫХ СПИСКОВ (SENTINEL) ---
        o = s.taboption('sentinel', form.ListValue, 'active_group', _('Принудительная группа нод'));
        o.description = _('Ручной выбор группы серверов отключает автоматический переход (Auto-Fallback) до сброса параметра в "Все доступные серверы (auto)".');
        o.value('auto', _('Все доступные серверы (auto)'));
        o.value('general', _('Обычные (Экономия трафика / День)'));
        o.value('lte', _('LTE / Белые списки (Ночь / Блокировки)'));
        o.value('game', _('Игровые (Низкий RTT)'));
        var knownActiveGroups = { 'auto': true, 'general': true, 'lte': true, 'game': true };
        uciGroups.forEach(function(g) {
            if (g.name && !knownActiveGroups[g.name]) {
                o.value(g.name, _('Группа: ') + g.name);
                knownActiveGroups[g.name] = true;
            }
        });
        o.default = 'auto';

        o = s.taboption('sentinel', form.Flag, 'auto_fallback_lte', _('Аварийный переход на LTE при глушении (Sentinel)'));
        o.description = _('Двухканальное зондирование: автоматически переключает маршрут на серверы белых списков (LTE), когда внешний интернет блокируют.');
        o.default = '1';
        o.rmempty = false;

        o = s.taboption('sentinel', form.Flag, 'schedule_lte_enabled', _('Переключение на LTE по расписанию'));
        o.description = _('Принудительно переключает на LTE-группу в заданный промежуток времени (например, при ночных глушениях). Переход по расписанию срабатывает мгновенно.');
        o.default = '0';
        o.rmempty = false;

        o = s.taboption('sentinel', form.Value, 'schedule_lte_start', _('Время начала LTE (ЧЧ:ММ)'));
        o.depends('schedule_lte_enabled', '1');
        o.placeholder = '21:00';
        o.default = '21:00';

        o = s.taboption('sentinel', form.Value, 'schedule_lte_end', _('Время окончания LTE (ЧЧ:ММ)'));
        o.depends('schedule_lte_enabled', '1');
        o.placeholder = '07:00';
        o.default = '07:00';

        // --- ВКЛАДКА МАРШРУТИЗАЦИИ СПИСКОВ ---
        o = s.taboption('routing_rules', form.ListValue, 'auto_learn_domains', _('Автоматическое добавление сайтов (Domain Learning)'));
        o.description = _('Отслеживает разорванные прямые TCP-сессии (TCP RST / сброс пакетов). При регулярных сбоях домен автоматически добавляется в список обхода custom_domains.');
        o.value('1', _('Включено'));
        o.value('0', _('Отключено'));
        o.default = '0';

        o = s.taboption('routing_rules', form.Value, 'learn_threshold', _('Порог сбоев для автодобавления'));
        o.depends('auto_learn_domains', '1');
        o.datatype = 'uinteger';
        o.default = '3';
        o.description = _('Количество зафиксированных сбросов соединения, после которых домен автоматически направляется в прокси.');

        o = s.taboption('routing_rules', form.ListValue, 'ruleset_update_interval', _('Интервал обновления списков'));
        o.value('24h', _('24 часа (каждый день)'));
        o.value('72h', _('72 часа (раз в 3 дня)'));
        o.value('168h', _('1 неделя'));
        o.default = '72h';

        o = s.taboption('routing_rules', form.DynamicList, 'custom_srs_rulesets', _('Пользовательские SRS списки (podkop-engine)'));
        o.description = _('Формат ввода: <code>Имя|URL|[direct|proxy]</code> (например: <code>antizapret|https://example.com/rule.srs|direct</code>).');
        o.placeholder = 'my_list|https://example.com/rule.srs|direct';

        o = constants.createRulesetsOption(
            s,
            'rulesets',
            _('Списки сервисов по умолчанию'),
            _('Выберите категории сервисов (поиск по названию, тегу или ключевым словам).')
        );
        o.tab = 'routing_rules';

        o = s.taboption('routing_rules', form.TextValue, 'custom_domains', _('Список доменов'));
        setupMultiLineOption(o, 'example.com\nsub.domain.org\n*.google.com');

        o = s.taboption('routing_rules', form.TextValue, 'custom_subnets', _('Список подсетей'));
        setupMultiLineOption(o, '1.1.1.0/24\n8.8.8.8/32');

        o = s.taboption('routing_rules', form.TextValue, 'custom_ports', _('Список портов'));
        setupMultiLineOption(o, '443\n8080\n50000:65535');

        // --- ВКЛАДКА НАСТРОЕК DNS И СЕТИ ---
        o = s.taboption('dns_settings', form.ListValue, 'dns_protocol', _('Протокол DNS'));
        o.value('doh', 'DoH');
        o.value('dot', 'DoT');
        o.value('udp', 'UDP');
        o.default = 'doh';

        o = s.taboption('dns_settings', form.Value, 'dns_server', _('DNS-сервер'));
        o.default = '1.1.1.1';
        o = s.taboption('dns_settings', form.ListValue, 'bootstrap_dns', _('Bootstrap DNS'));
        o.value('77.88.8.8', 'Yandex');
        o.value('1.1.1.1', 'Cloudflare');
        o.default = '77.88.8.8';

        o = s.taboption('dns_settings', widgets.DeviceSelect, 'proxy_ifaces', _('Интерфейсы для проксирования (TProxy)'));
        o.multiple = true;
        o.noaliases = true;
        o.default = ['br-lan'];
        o.rmempty = false;
        o.description = _('Системные интерфейсы Linux (например: br-lan, wg0), с которых трафик перехватывается в прокси. Демон автоматически применяет для них rp_filter=2 и forwarding=1 в ядре.');

        if (hasPublicSub) {
            o = s.taboption('public_sub', form.Flag, 'public_sub_enabled', _('Включить публичный сервер подписки'));
            o.description = _('Запускает изолированный HTTP-сервер на выделенном порту для мобильных клиентов (Happ, v2rayNG, Clash).');
            o.default = '0';
            o.rmempty = false;

            o = s.taboption('public_sub', form.Value, 'public_sub_port', _('Порт сервера подписки'));
            o.depends('public_sub_enabled', '1');
            o.datatype = 'port';
            o.default = '9443';
            var origPortRender = o.render;
            o.render = function() {
                return Promise.resolve(origPortRender.apply(this, arguments)).then(function(node) {
                    var input = node.querySelector('input');
                    if (input) {
                        input.id = 'cb-sub-port-input';
                        input.addEventListener('input', window.cheburUpdateSubLinkPreview);
                        input.addEventListener('change', window.cheburUpdateSubLinkPreview);
                    }
                    return node;
                });
            };

            o = s.taboption('public_sub', form.Value, 'public_sub_token', _('Секретный токен подписки'));
            o.depends('public_sub_enabled', '1');
            o.description = _('Токен защищает подписку от несанкционированного доступа. Доступен только при передаче токена в пути URL.');
            o.placeholder = '32-значный hex-токен';

            var origTokenRender = o.render;
            o.render = function() {
                return Promise.resolve(origTokenRender.apply(this, arguments)).then(function(node) {
                    var input = node.querySelector('input');
                    if (input && input.parentNode) {
                        input.id = 'cb-sub-token-input';
                        input.addEventListener('input', window.cheburUpdateSubLinkPreview);
                        input.addEventListener('change', window.cheburUpdateSubLinkPreview);

                        var genBtn = E('button', {
                            'class': 'btn cbi-button-action',
                            'type': 'button',
                            'style': 'margin-left: 8px; white-space: nowrap;',
                            'click': window.cheburGenSubToken
                        }, [ E('span', {}, '🔑 '), _('Сгенерировать токен') ]);

                        input.parentNode.appendChild(genBtn);
                    }
                    return node;
                });
            };

            var o_sub_link = s.taboption('public_sub', form.DummyValue, '_sub_link_display', _('Ссылка для клиента Happ'));
            o_sub_link.depends('public_sub_enabled', '1');
            o_sub_link.rawhtml = true;
            o_sub_link.default = '' +
                '<div style="padding: 12px; border: 1px solid var(--cb-border); border-radius: 6px; background: var(--cb-bg-card); margin-bottom: 12px;">' +
                    '<div style="font-size: 12px; color: var(--cb-text-muted); margin-bottom: 6px;">' +
                        _('Скопируйте эту ссылку и вставьте в приложение Happ (или любой совместимый клиент) в качестве подписки:') +
                    '</div>' +
                    '<div id="cb-sub-link-text" class="cb-link-box" style="margin-bottom: 8px;">' +
                        _('(Загрузка ссылки...)') +
                    '</div>' +
                    '<button type="button" class="btn cbi-button-apply" onclick="window.cheburCopySubLink()">' +
                        '📋 ' + _('Копировать ссылку') +
                    '</button>' +
                '</div>';

            var origSubLinkRender = o_sub_link.render;
            o_sub_link.render = function() {
                return Promise.resolve(origSubLinkRender.apply(this, arguments)).then(function(node) {
                    setTimeout(window.cheburUpdateSubLinkPreview, 100);
                    return node;
                });
            };
        }

        var o_upd = s.taboption('updates', form.DummyValue, '_update_panel', _('Управление версиями'));
        o_upd.rawhtml = true;
        o_upd.default = '' +
            '<div style="margin-bottom:15px; padding:15px; border:1px solid var(--cb-border); border-radius:6px; background:var(--cb-bg-card);">' +
                '<div id="ws-update-status" style="margin-bottom:15px; font-family:monospace; color:var(--cb-text-muted); font-size:13px;">' +
                    _('Ожидание ручной проверки релизов...') +
                '</div>' +
                '<div style="display:flex; gap:10px; flex-wrap:wrap;">' +
                    '<button class="btn cbi-button-apply" onclick="window.cheburCheckUpdates(event)">' + _('Проверить наличие обновлений') + '</button>' +
                    '<button class="btn cbi-button-action" id="ws-btn-upgrade" style="display:none;" onclick="window.cheburPerformUpgrade(event)">' + _('Установить все обновления') + '</button>' +
                '</div>' +
            '</div>';

        o = s.taboption('updates', form.ListValue, 'update_channel', _('Канал обновлений'));
        o.value('release', _('Стабильный (Release)'));
        o.value('beta', _('Бета-версии (Beta / Pre-release)'));
        o.default = 'release';
        o.description = _('На стабильном канале приходят только проверенные версии. В бета-канале доступны самые свежие функции.');

        o = s.taboption('updates', form.Flag, 'auto_update', _('Автоматическое обновление'));
        o.description = _('Фоновая периодическая проверка доступных релизов на GitHub и в opkg/apk.');
        o.default = '0';
        o.rmempty = false;

        // --- 3. СЕКЦИЯ ПОДПИСОК ---
        var subSec = m.section(form.GridSection, 'subscription', _('Подписки (провайдеры)'));
        subSec.anonymous = true;
        subSec.addremove = true;
        subSec.sortable = true;

        o = subSec.option(form.Flag, 'enabled', _('Вкл'));
        o.default = '1';
        o.rmempty = false;
        o.editable = true;

        o = subSec.option(form.Value, 'name', _('Наименование'));
        o.rmempty = false;
        o.editable = true;

        o = subSec.option(form.ListValue, 'update_interval', _('Обновление'));
        o.value('1h', _('Каждый час (1 ч)'));
        o.value('3h', _('Каждые 3 часа (3 ч)'));
        o.value('6h', _('Каждые 6 часов (6 ч)'));
        o.value('12h', _('Каждые 12 часов (12 ч)'));
        o.value('24h', _('Раз в сутки (24 ч)'));
        o.default = '24h';
        o.editable = true;

        o = subSec.option(form.Value, 'url', _('URL подписки'));
        o.modalonly = true;

        o = subSec.option(form.ListValue, 'filter_mode', _('Режим фильтрации серверов'));
        o.value('exclude', _('Исключить (Blacklist)'));
        o.value('include', _('Оставить только совпадающие (Whitelist)'));
        o.default = 'exclude';
        o.modalonly = true;

        o = subSec.option(form.DynamicList, 'exclude_regex', _('Регулярные выражения (RegExp)'));
        o.modalonly = true;

        o = subSec.option(form.ListValue, 'user_agent', _('User-Agent'));
        o.value('Happ/4.2.0 (iPhone; iOS 18.0; Scale/3.00)', 'Happ 4.2.0 (iOS)');
        o.value('Happ/4.1.3 (iPhone; iOS 17.5.1; Scale/3.00)', 'Happ 4.1.3 (iOS)');
        o.value('v2rayNG/1.8.12', 'v2rayNG (Android)');
        o.value('ClashforWindows/0.20.39', 'Clash / Mihomo');
        o.value('sing-box', 'Sing-Box');
        o.value('Shadowrocket/2.2.35', 'Shadowrocket');
        o.value('curl/8.19.0', 'curl / Generic');
        o.default = 'Happ/4.2.0 (iPhone; iOS 18.0; Scale/3.00)';
        o.modalonly = true;

        o = subSec.option(form.Value, 'hwid', _('HWID (опционально)'));
        o.modalonly = true;

        // --- 4. СЕКЦИЯ МАРШРУТИЗАЦИИ СЕРВИСОВ ---
        var routeSec = m.section(form.GridSection, 'route_policy', _('Правила маршрутизации (Route Policies)'));
        routeSec.anonymous = true;
        routeSec.addremove = true;
        routeSec.sortable = true;

        o = routeSec.option(form.Flag, 'enabled', _('Вкл'));
        o.default = '1';
        o.rmempty = false;
        o.editable = true;

        o = routeSec.option(form.Value, 'name', _('Имя правила'));
        o.rmempty = false;
        o.editable = true;

        o = constants.createRulesetsOption(routeSec, 'rulesets', _('Списки'));
        o.editable = true;

        o = routeSec.option(form.ListValue, 'outbound', _('Сервер / группа выхода'));
        o.value('PROXY', _('PROXY / AUTO'));
        o.value('direct-out', _('Direct'));

        var knownRouteOutbounds = { 'PROXY': true, 'direct-out': true };
        uciGroups.forEach(function(g) {
            if (g.name && !knownRouteOutbounds[g.name]) {
                o.value(g.name, _('Группа: ') + g.name);
                knownRouteOutbounds[g.name] = true;
            }
        });
        (uci.sections('cheburnet', 'route_policy') || []).forEach(function(rp) {
            if (rp.outbound && !knownRouteOutbounds[rp.outbound]) {
                o.value(rp.outbound, rp.outbound);
                knownRouteOutbounds[rp.outbound] = true;
            }
        });
        o.editable = true;

        var apiToken = uci.get('cheburnet', 'main', 'api_token') || '';
        var nodeReqHeaders = {};
        if (apiToken) {
            nodeReqHeaders['X-API-Token'] = apiToken;
        }

        var outboundSelect = o;
        fetch('http://' + window.location.hostname + ':8088/api/v1/nodes', {
            headers: nodeReqHeaders
        })
            .then(function(r) { return r.ok ? r.json() : []; })
            .then(function(nodes) {
                if (Array.isArray(nodes)) {
                    nodes.forEach(function(n) {
                        if (!knownRouteOutbounds[n.tag]) {
                            outboundSelect.value(n.tag, n.tag + ' (' + n.protocol + ')');
                            knownRouteOutbounds[n.tag] = true;
                        }
                    });
                }
            })
            .catch(function() {});

        o = routeSec.option(form.TextValue, 'custom_domains', _('Дополнительные домены'));
        setupMultiLineOption(o, 'example.com\nsub.domain.org');
        o.modalonly = true;

        o = routeSec.option(form.TextValue, 'custom_subnets', _('Дополнительные подсети'));
        setupMultiLineOption(o, '1.1.1.0/24\n8.8.8.8/32');
        o.modalonly = true;

        // --- 5. СЕКЦИЯ ПОЛИТИК УСТРОЙСТВ (CLIENT POLICIES) ---
        var clientSec = m.section(form.GridSection, 'client_rule', _('Правила для устройств (Client Policy)'));
        clientSec.anonymous = true;
        clientSec.addremove = true;
        clientSec.sortable = true;

        o = clientSec.option(form.Flag, 'enabled', _('Вкл'));
        o.default = '1';
        o.rmempty = false;
        o.editable = true;

        o = clientSec.option(form.Value, 'name', _('Имя устройства'));
        o.rmempty = false;
        o.editable = true;

        o = clientSec.option(form.Value, 'target', _('IP или MAC'));
        o.editable = true;
        for (var mac in hosts) {
            if (hosts[mac].ipv4 && hosts[mac].ipv4.length > 0) {
                var hostIP = hosts[mac].ipv4[0];
                var hostLabel = (hosts[mac].name ? hosts[mac].name + ' (' + hostIP + ')' : hostIP) + ' [' + mac + ']';
                o.value(hostIP, hostLabel);
            }
        }

        o = clientSec.option(form.ListValue, 'mode', _('Режим'));
        o.value('rules', _('По спискам'));
        o.value('full_proxy', _('Всё в прокси'));
        o.value('direct', _('Direct'));
        o.default = 'rules';
        o.editable = true;

        o = clientSec.option(form.ListValue, 'outbound', _('Шлюз выхода'));
        o.depends('mode', 'full_proxy');
        o.value('', _('По умолчанию (PROXY / Основной)'));
        o.value('direct-out', _('Direct (Напрямую)'));

        var knownClientOutbounds = { '': true, 'direct-out': true };
        uciGroups.forEach(function(g) {
            if (g.name && !knownClientOutbounds[g.name]) {
                o.value(g.name, _('Группа: ') + g.name);
                knownClientOutbounds[g.name] = true;
            }
        });
        (uci.sections('cheburnet', 'client_rule') || []).forEach(function(cr) {
            if (cr.outbound && !knownClientOutbounds[cr.outbound]) {
                o.value(cr.outbound, cr.outbound);
                knownClientOutbounds[cr.outbound] = true;
            }
        });
        o.editable = true;

        var clientOutboundSelect = o;
        fetch('http://' + window.location.hostname + ':8088/api/v1/nodes', {
            headers: nodeReqHeaders
        })
            .then(function(r) { return r.ok ? r.json() : []; })
            .then(function(nodes) {
                if (Array.isArray(nodes)) {
                    nodes.forEach(function(n) {
                        if (!knownClientOutbounds[n.tag]) {
                            clientOutboundSelect.value(n.tag, n.tag + ' (' + n.protocol + ')');
                            knownClientOutbounds[n.tag] = true;
                        }
                    });
                }
            })
            .catch(function() {});

        // --- 6. СЕКЦИЯ ГРУПП КЛАССИФИКАЦИИ СЕРВЕРОВ (NODE GROUPS) ---
        var groupSec = m.section(form.GridSection, 'node_group', _('Группы серверов и Multi-WAN (Node Groups)'));
        groupSec.anonymous = true;
        groupSec.addremove = true;
        groupSec.sortable = true;

        o = groupSec.option(form.Flag, 'enabled', _('Вкл'));
        o.default = '1';
        o.rmempty = false;
        o.editable = true;

        o = groupSec.option(form.Value, 'name', _('Имя группы'));
        o.placeholder = 'lte / game / stream';
        o.rmempty = false;
        o.validate = function(section_id, value) {
            if (!value || !/^[a-z0-9_-]{1,32}$/.test(value)) {
                return _('Имя группы должно содержать от 1 до 32 символов (строчные латинские буквы, цифры, тире или подчёркивание)');
            }
            return true;
        };
        o.editable = true;

        o = groupSec.option(form.Value, 'priority', _('Приоритет'));
        o.datatype = 'integer';
        o.default = '50';
        o.editable = true;

        o = groupSec.option(form.Value, 'bind_interface', _('Интерфейс выхода (Multi-WAN)'));
        o.placeholder = 'wwan0 / eth1 / wan';
        o.editable = true;
        o.description = _('Имя физического сетевого интерфейса Linux для отправки туннелей этой группы (Policy Routing / Dual-WAN).');

        o = groupSec.option(form.DynamicList, 'regex', _('Регулярные выражения (RegExp)'));
        o.placeholder = '(?i)(lte|white|ru-direct)';
        o.editable = true;

        var sectionBindings = [
            { sec: statusSec, tab: 'overview', isCard: false },
            { sec: s,         tab: 'settings', isCard: true },
            { sec: subSec,    tab: 'subs',     isCard: true },
            { sec: routeSec,  tab: 'routing',  isCard: true },
            { sec: clientSec, tab: 'clients',  isCard: true },
            { sec: groupSec,  tab: 'clients',  isCard: true }
        ];

        sectionBindings.forEach(function(item) {
            var origRender = item.sec.render;
            item.sec.render = function() {
                return Promise.resolve(origRender.apply(this, arguments)).then(function(node) {
                    if (node) {
                        node.setAttribute('data-cb-tab', item.tab);
                        if (item.isCard) {
                            node.classList.add('cb-section-card');
                        }
                    }
                    return node;
                });
            };
        });

        function syncActiveTabState(rootNode) {
            if (!rootNode) return;
            var boundNodes = rootNode.querySelectorAll('[data-cb-tab]');
            if (!boundNodes || boundNodes.length === 0) return;

            var activeTab = 'overview';
            try {
                var saved = sessionStorage.getItem('cheburnet_active_tab');
                if (saved) activeTab = saved;
            } catch (e) {}

            var navBar = rootNode.querySelector('.cb-nav-bar');
            if (!navBar) {
                var tabs = [
                    { id: 'overview', label: _('Обзор и узлы') },
                    { id: 'settings', label: _('Основные') },
                    { id: 'subs',     label: _('Подписки') },
                    { id: 'routing',  label: _('Маршрутизация') },
                    { id: 'clients',  label: _('Устройства') }
                ];
                navBar = E('div', { 'class': 'cb-nav-bar' });
                tabs.forEach(function(t) {
                    var badge = E('span', {
                        'id': 'cb-tab-badge-' + t.id,
                        'class': 'cb-nav-badge',
                        'style': 'display: none;'
                    }, '');

                    var btn = E('button', {
                        'type': 'button',
                        'class': 'cb-nav-btn' + (t.id === activeTab ? ' is-active' : ''),
                        'data-tab-id': t.id,
                        'click': function() {
                            try { sessionStorage.setItem('cheburnet_active_tab', t.id); } catch (e) {}
                            syncActiveTabState(rootNode);
                        }
                    }, [
                        E('span', {}, t.label),
                        badge
                    ]);
                    navBar.appendChild(btn);
                });
                var firstSec = boundNodes[0];
                if (firstSec && firstSec.parentNode) {
                    firstSec.parentNode.insertBefore(navBar, firstSec);
                }
            }

            navBar.querySelectorAll('.cb-nav-btn').forEach(function(btn) {
                btn.classList.toggle('is-active', btn.getAttribute('data-tab-id') === activeTab);
            });

            boundNodes.forEach(function(secNode) {
                secNode.classList.toggle('cb-section-hidden', secNode.getAttribute('data-cb-tab') !== activeTab);
            });

            if (typeof window.cheburUpdateTabBadges === 'function') {
                window.cheburUpdateTabBadges();
            }
        }

        this._syncActiveTabState = syncActiveTabState;

        var origMapRender = m.render;
        m.render = function() {
            return Promise.resolve(origMapRender.apply(this, arguments)).then(function(mapNode) {
                syncActiveTabState(mapNode);
                return mapNode;
            });
        };

        return m.render();
    },

    handleSaveApply: function(ev, mode) {
        var self = this;
        if (document.activeElement && typeof document.activeElement.blur === 'function') {
            document.activeElement.blur();
        }
        ui.showIndicator('saving-cheburnet', _('Применение конфигурации без перезагрузки...'));
        var savePromise = this.formMap ? this.formMap.save() : this.handleSave(ev);
        return savePromise.then(function() {
            return uci.save().then(function() {
                return uci.apply().then(function() {
                    uci.unload('cheburnet');
                    return uci.load('cheburnet').then(function() {
                        setTimeout(function() {
                            ui.hideIndicator('saving-cheburnet');
                            ui.addNotification(null, E('p', {}, _('Настройки сохранены и применены')), 'info');
                            if (typeof self._syncActiveTabState === 'function') {
                                self._syncActiveTabState(document.querySelector('.cbi-map'));
                            }
                            window.cheburRefreshDashboardUI();
                        }, 1200);
                    });
                });
            });
        }).catch(function(err) {
            ui.hideIndicator('saving-cheburnet');
            ui.addNotification(null, E('p', {}, _('Ошибка сохранения: ') + err), 'error');
        });
    }
});