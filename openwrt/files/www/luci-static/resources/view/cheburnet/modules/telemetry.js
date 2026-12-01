'use strict';
'require baseclass';
'require ui';
'require uci';

return baseclass.extend({
    getChannelBadge: function(channel) {
        var ch = (channel || 'release').toLowerCase();
        var isBeta = (ch === 'beta' || ch === 'prerelease');
        var label = isBeta ? _('Бета (Beta)') : _('Релиз (Release)');
        var style = isBeta
            ? 'background:var(--cb-warn-bg); color:var(--cb-warn-text); border:1px solid var(--cb-warn-border);'
            : 'background:var(--cb-ok-bg); color:var(--cb-ok-text); border:1px solid var(--cb-ok-border);';

        return '<span style="display:inline-block; padding:1px 7px; border-radius:4px; font-weight:600; font-size:11px; ' + style + '">' + label + '</span>';
    },

    formatComponentStatus: function(name, comp) {
        if (!comp || !comp.installed) {
            return '<li>' + name + ': <span style="color:var(--cb-text-muted);">' + _('Не установлен') + '</span></li>';
        }
        var currentVer = comp.current ? ('v' + comp.current.replace(/^v/, '')) : _('неизвестно');
        var latestVer = comp.latest ? ('v' + comp.latest.replace(/^v/, '')) : currentVer;

        if (comp.has_update) {
            return '<li>' + name + ': <b>' + currentVer + '</b> → <span style="color:var(--cb-ok-text); font-weight:bold;">' + latestVer + ' (' + _('Доступно обновление') + ')</span></li>';
        }
        return '<li>' + name + ': <b>' + currentVer + '</b> → <span style="color:var(--cb-text-muted);">' + _('Актуально') + '</span></li>';
    },

    renderUpdateReport: function(r) {
        var statusDiv = document.getElementById('ws-update-status');
        var btnUpgrade = document.getElementById('ws-btn-upgrade');

        if (r && r.update_channel) {
            var chBadge = document.getElementById('update-channel-badge');
            if (chBadge) {
                chBadge.innerHTML = this.getChannelBadge(r.update_channel);
            }
        }

        if (!statusDiv) return;

        if (!r || (!r.cheburnet && !r.sing_box)) {
            statusDiv.innerHTML = '<span style="color:var(--cb-err-text);">' + _('Не удалось получить данные о версиях релизов.') + '</span>';
            return;
        }

        var html = '<ul style="margin:0; padding-left:20px; line-height: 1.8; color:var(--cb-text-main);">';
        html += this.formatComponentStatus('Chebur.NET', r.cheburnet);
        html += this.formatComponentStatus('podkop-engine', r.sing_box);
        html += '</ul>';

        var hasAppUpdate = !!(r.cheburnet && r.cheburnet.has_update);
        var hasSbUpdate = !!(r.sing_box && r.sing_box.installed && r.sing_box.has_update);

        if (!hasAppUpdate && !hasSbUpdate) {
            html += '<div style="margin-top:8px; color:var(--cb-ok-text); font-size:12px;">✔ ' + _('Все компоненты обновлены до актуальных версий.') + '</div>';
        }
        statusDiv.innerHTML = html;

        if (btnUpgrade) {
            btnUpgrade.style.display = (hasAppUpdate || hasSbUpdate) ? 'inline-block' : 'none';
        }
    },

    showUpdateNotification: function(data) {
        var banner = document.getElementById('update-notification-banner');
        var txt = document.getElementById('update-banner-text');
        if (!banner || !txt) return;

        if (!data) {
            banner.style.display = 'none';
            return;
        }

        var alerts = [];
        if (data.cheburnet && data.cheburnet.has_update) {
            alerts.push('Chebur.NET: ' + data.cheburnet.current + ' → ' + data.cheburnet.latest);
        }
        if (data.sing_box && data.sing_box.installed && data.sing_box.has_update) {
            alerts.push('podkop-engine: ' + data.sing_box.current + ' → ' + data.sing_box.latest);
        }

        if (alerts.length > 0) {
            txt.textContent = _('Доступны обновления компонентов: ') + alerts.join(' | ');
            banner.style.display = 'flex';
            banner.style.background = 'var(--cb-warn-bg)';
            banner.style.border = '1px solid var(--cb-warn-border)';
            banner.style.color = 'var(--cb-warn-text)';
        } else {
            txt.textContent = '';
            banner.style.display = 'none';
        }
    },

    refreshStatus: function() {
        var host = window.location.hostname;
        var apiToken = uci.get('cheburnet', 'main', 'api_token') || '';
        var headers = {};
        if (apiToken) {
            headers['X-API-Token'] = apiToken;
        }

        fetch('http://' + host + ':8088/api/v1/status')
            .then(function(r) { return r.ok ? r.json() : null; })
            .then(function(data) {
                if (!data) return;
                var statusEl = document.getElementById('daemon-status');
                if (statusEl) {
                    statusEl.textContent = '● ' + _('Онлайн');
                    statusEl.style.color = 'var(--cb-ok-text)';
                }
                var countEl = document.getElementById('total-nodes');
                var visibleBadge = document.getElementById('cb-nodes-visible-count');
                var rawCount = (data.total_nodes !== undefined) ? data.total_nodes : data.nodes_count;
                if (rawCount !== undefined) {
                    var cleanCount = Math.max(0, parseInt(rawCount, 10) - (rawCount > 0 ? 0 : 0));
                    if (countEl) countEl.textContent = String(cleanCount);
                    if (visibleBadge && (!visibleBadge.textContent || visibleBadge.textContent === '0')) {
                        visibleBadge.textContent = String(cleanCount);
                    }
                }
                var ipEl = document.getElementById('outbound-ip');
                if (ipEl && data.outbound_ip) ipEl.textContent = data.outbound_ip;
            })
            .catch(function() {});

        fetch('http://' + host + ':8088/api/v1/updates/check', { headers: headers })
            .then(function(r) { return r.ok ? r.json() : null; })
            .then(function(rep) {
                if (!rep) return;
                this.showUpdateNotification(rep);
                this.renderUpdateReport(rep);
            }.bind(this))
            .catch(function() {});
    },

    createTelemetrySection: function(nodesModule) {
        var self = this;
        window.cheburProblems = {};
        window.cheburLastDiagSnapshot = null;
        window.cheburActiveNodeTag = '';

        var isSyncingDelays = false;
        var currentFilterMode = 'all';
        var currentSearchQuery = '';
        var sortByLatencyAsc = false;

        function getAuthHeaders(customHeaders) {
            var headers = customHeaders || {};
            var apiToken = uci.get('cheburnet', 'main', 'api_token') || '';
            if (apiToken) {
                headers['X-API-Token'] = apiToken;
            }
            return headers;
        }

        function applyNodesFilterAndSort() {
            var listEl = document.getElementById('chebur-nodes-list');
            var countBadge = document.getElementById('cb-nodes-visible-count');
            if (!listEl) return;

            var items = Array.prototype.slice.call(listEl.querySelectorAll('.cb-node-item'));
            var q = currentSearchQuery.trim().toLowerCase();

            if (sortByLatencyAsc) {
                items.sort(function(a, b) {
                    var la = parseInt(a.getAttribute('data-latency') || '999999', 10);
                    var lb = parseInt(b.getAttribute('data-latency') || '999999', 10);
                    if (la !== lb) return la - lb;
                    return parseInt(a.getAttribute('data-idx') || '0', 10) - parseInt(b.getAttribute('data-idx') || '0', 10);
                });
            } else {
                items.sort(function(a, b) {
                    return parseInt(a.getAttribute('data-idx') || '0', 10) - parseInt(b.getAttribute('data-idx') || '0', 10);
                });
            }

            var visible = 0;
            var total = items.length;

            items.forEach(function(item) {
                listEl.appendChild(item);
                var searchHaystack = (item.getAttribute('data-search') || '').toLowerCase();
                var subName = item.getAttribute('data-sub') || '';
                var isOnline = item.getAttribute('data-online') === '1';

                var matchesSearch = (!q || searchHaystack.indexOf(q) !== -1);
                var matchesMode = true;
                if (currentFilterMode === 'online') {
                    matchesMode = isOnline;
                } else if (currentFilterMode.indexOf('sub:') === 0) {
                    matchesMode = (subName === currentFilterMode.slice(4));
                }

                if (matchesSearch && matchesMode) {
                    item.style.display = '';
                    visible++;
                } else {
                    item.style.display = 'none';
                }
            });

            if (countBadge) {
                countBadge.textContent = (visible === total) ? String(total) : (visible + ' / ' + total);
            }
        }

        function updateBannerContent() {
            var banner = document.getElementById('diag-banner');
            var content = document.getElementById('diag-banner-content');
            if (!banner || !content) return;

            var snap = window.cheburLastDiagSnapshot;
            if (!snap) {
                banner.style.background = 'var(--cb-badge-bg)';
                banner.style.border = '1px solid var(--cb-badge-border)';
                banner.style.color = 'var(--cb-text-muted)';
                content.textContent = '● ' + _('Инициализация системы диагностики...');
                return;
            }

            var pList = Object.values(window.cheburProblems || {});
            if (pList.length === 0) {
                banner.style.background = 'var(--cb-ok-bg)';
                banner.style.border = '1px solid var(--cb-ok-border)';
                banner.style.color = 'var(--cb-ok-text)';
                content.innerHTML = '● ' + _('Все системы работают штатно &middot; Проверок: ') + '<strong>' + (snap.total_checks || 15) + '</strong>';
                var container = document.getElementById('diag-problems-container');
                if (container) container.innerHTML = '';
                return;
            }

            var hasCrit = pList.some(function(p) { return p.severity === 'critical'; });
            banner.style.background = hasCrit ? 'var(--cb-err-bg)' : 'var(--cb-warn-bg)';
            banner.style.border = hasCrit ? '1px solid var(--cb-err-border)' : '1px solid var(--cb-warn-border)';
            banner.style.color = hasCrit ? 'var(--cb-err-text)' : 'var(--cb-warn-text)';
            content.innerHTML = '▲ ' + _('Обнаружены проблемы: ') + '<strong>' + pList.length + '</strong>';
        }

        function executeProblemAction(action, btnEl) {
            if (!action) return;
            btnEl.disabled = true;
            btnEl.textContent = _('Выполняется...');

            var controller = new AbortController();
            var timeoutId = setTimeout(function() { controller.abort(); }, 6000);

            fetch('http://' + window.location.hostname + ':8088/api/v1/actions/' + action, {
                method: 'POST',
                headers: getAuthHeaders(),
                signal: controller.signal
            })
            .then(function(r) {
                clearTimeout(timeoutId);
                if (!r.ok) throw new Error('HTTP ' + r.status);
                return r.json();
            })
            .then(function() {
                btnEl.textContent = _('Запрос отправлен');
                setTimeout(fetchDiagnosticsOnce, 1200);
            })
            .catch(function(err) {
                clearTimeout(timeoutId);
                btnEl.disabled = false;
                btnEl.textContent = _('Ошибка');
                ui.addNotification(null, E('p', {}, _('Ошибка вызова действия: ') + err), 'error');
            });
        }

        function renderProblemsCards() {
            var container = document.getElementById('diag-problems-container');
            if (!container) return;
            container.innerHTML = '';

            var pList = Object.values(window.cheburProblems || {});
            if (pList.length === 0) return;

            pList.forEach(function(prob) {
                var isCrit = (prob.severity === 'critical');
                var cardBg = isCrit ? 'var(--cb-err-bg)' : 'var(--cb-warn-bg)';
                var cardBorder = isCrit ? 'var(--cb-err-border)' : 'var(--cb-warn-border)';
                var msgColor = isCrit ? 'var(--cb-err-text)' : 'var(--cb-warn-text)';

                var actionBtn = null;
                if (prob.recoverable && prob.action) {
                    actionBtn = E('button', {
                        'class': 'btn cbi-button-action',
                        'style': 'margin: 0; font-size: 11px; padding: 4px 12px; white-space: nowrap; font-weight: bold;',
                        'click': function(e) {
                            e.preventDefault();
                            executeProblemAction(prob.action, this);
                        }
                    }, _('Исправить'));
                }

                var leftChildren = [
                    E('div', { 'style': 'display: flex; align-items: center; gap: 8px; flex-wrap: wrap;' }, [
                        E('span', { 'style': 'font-weight: bold; font-size: 13px; color: ' + msgColor + ';' }, prob.message || _('Ошибка системы')),
                        E('span', { 'style': 'font-size: 10px; padding: 1px 6px; border-radius: 4px; background: var(--cb-badge-bg); border: 1px solid var(--cb-border); color: var(--cb-text-muted); font-weight: 600;' }, prob.component || _('система'))
                    ])
                ];

                var cardChildren = [
                    E('div', { 'style': 'display: flex; flex-direction: column; gap: 4px;' }, leftChildren)
                ];
                if (actionBtn) {
                    cardChildren.push(E('div', {}, [actionBtn]));
                }

                var card = E('div', {
                    'id': 'problem-card-' + prob.id,
                    'style': 'padding: 10px 14px; border-radius: 6px; background: ' + cardBg + '; border: 1px solid ' + cardBorder + '; display: flex; justify-content: space-between; align-items: center; gap: 15px; margin-bottom: 8px;'
                }, cardChildren);

                container.appendChild(card);
            });
        }

        function renderDiagnosticSnapshot(snap) {
            if (!snap) return;
            window.cheburLastDiagSnapshot = snap;

            var newProbMap = {};
            if (Array.isArray(snap.problems)) {
                snap.problems.forEach(function(prob) {
                    if (prob && prob.id) {
                        newProbMap[prob.id] = prob;
                    }
                });
            }
            window.cheburProblems = newProbMap;

            renderProblemsCards();
            updateBannerContent();
        }

        function fetchDiagnosticsOnce() {
            var host = window.location.hostname;
            var controller = new AbortController();
            var timeoutId = setTimeout(function() { controller.abort(); }, 3500);

            fetch('http://' + host + ':8088/api/v1/diagnostics', { signal: controller.signal })
                .then(function(r) {
                    clearTimeout(timeoutId);
                    return r.ok ? r.json() : null;
                })
                .then(function(snap) {
                    if (snap) {
                        renderDiagnosticSnapshot(snap);
                    }
                })
                .catch(function() {
                    clearTimeout(timeoutId);
                });
        }

        function checkUpdatesOnce() {
            var host = window.location.hostname;
            fetch('http://' + host + ':8088/api/v1/updates/check', {
                headers: getAuthHeaders()
            })
            .then(function(r) { return r.ok ? r.json() : null; })
            .then(function(data) {
                if (data) {
                    self.showUpdateNotification(data);
                    self.renderUpdateReport(data);
                }
            })
            .catch(function() {});
        }

        function syncClashDelays() {
            if (isSyncingDelays) return;
            isSyncingDelays = true;

            var headers = {};
            var secretInput = document.getElementById('cb-clash-secret-input');
            var secret = (secretInput && secretInput.value) ? secretInput.value.trim() : (uci.get('cheburnet', 'main', 'clash_api_secret') || '');

            if (secret) {
                headers['Authorization'] = 'Bearer ' + secret;
            }

            fetch('http://' + window.location.hostname + ':9090/proxies', { headers: headers })
                .then(function(r) { return r.ok ? r.json() : null; })
                .then(function(data) {
                    if (!data || !data.proxies) return;

                    var proxyGroup = data.proxies['PROXY'] || data.proxies['proxy'];
                    var autoGroup = data.proxies['auto'] || data.proxies['AUTO'];
                    var autoCurrentBest = (autoGroup && autoGroup.now) ? autoGroup.now : '';

                    if (proxyGroup && proxyGroup.now) {
                        if (proxyGroup.now === 'auto' || proxyGroup.now === 'AUTO') {
                            nodesModule.highlightActiveNode('auto', autoCurrentBest);
                        } else {
                            nodesModule.highlightActiveNode(proxyGroup.now, '');
                        }
                    }

                    var cardProto = document.getElementById('active-server-proto');
                    if (cardProto) {
                        var activeTag = (proxyGroup && proxyGroup.now === 'auto') ? autoCurrentBest : (proxyGroup ? proxyGroup.now : '');
                        var subMatch = activeTag ? activeTag.match(/^\[([^\]]+)\]/) : null;
                        var groupLabel = subMatch ? (_('Подписка: ') + subMatch[1]) : _('Пул: основной');
                        var modeLabel = (proxyGroup && (proxyGroup.now === 'auto' || proxyGroup.now === 'AUTO'))
                            ? _('Режим: Автовыбор (URLTest)')
                            : _('Режим: Ручной выбор');
                        cardProto.textContent = modeLabel + ' · ' + groupLabel;
                    }

                    var autoDelay = 0;
                    if (autoCurrentBest && data.proxies[autoCurrentBest]) {
                        var bestInfo = data.proxies[autoCurrentBest];
                        if (bestInfo.history && bestInfo.history.length > 0) {
                            autoDelay = bestInfo.history[bestInfo.history.length - 1].delay || 0;
                        }
                    }
                    if (autoDelay > 0) {
                        nodesModule.updateNodeUI('auto', autoDelay);
                    }

                    Object.entries(data.proxies).filter(function(pair) {
                        return !['DIRECT', 'REJECT', 'PROXY', 'GLOBAL', 'auto', 'AUTO', 'auto-out'].includes(pair[0]);
                    }).forEach(function(pair) {
                        var tag = pair[0];
                        var info = pair[1];
                        var delay = (info.history && info.history.length > 0) ? (info.history[info.history.length - 1].delay || 0) : 0;
                        nodesModule.updateNodeUI(tag, delay);
                    });

                    if (currentFilterMode === 'online' || sortByLatencyAsc) {
                        applyNodesFilterAndSort();
                    }
                })
                .catch(function() {})
                .finally(function() { isSyncingDelays = false; });
        }

        function syncRealtimeStatus() {
            fetch('http://' + window.location.hostname + ':8088/api/v1/status')
                .then(function(r) { return r.json(); })
                .then(function(data) {
                    var statusEl = document.getElementById('daemon-status');
                    if (statusEl) {
                        statusEl.textContent = '● ' + _('Онлайн');
                        statusEl.style.color = 'var(--cb-ok-text)';
                    }
                    var chBadge = document.getElementById('update-channel-badge');
                    if (chBadge && data.update_channel) {
                        chBadge.innerHTML = self.getChannelBadge(data.update_channel);
                    }
                    var ipEl = document.getElementById('outbound-ip');
                    if (ipEl && data.outbound_ip) ipEl.textContent = data.outbound_ip;

                    if (data.active_node && !window.cheburActiveNodeTag) {
                        nodesModule.highlightActiveNode(data.active_node, '');
                    }
                })
                .catch(function() {
                    var statusEl = document.getElementById('daemon-status');
                    if (statusEl) {
                        statusEl.textContent = '● ' + _('Офлайн');
                        statusEl.style.color = 'var(--cb-err-text)';
                    }
                });
        }

        function connectWebSocket() {
            var host = window.location.hostname;
            var apiToken = uci.get('cheburnet', 'main', 'api_token') || '';
            var wsUrl = 'ws://' + host + ':8088/ws/telemetry' + (apiToken ? ('?token=' + encodeURIComponent(apiToken)) : '');

            var ws = new WebSocket(wsUrl);
            window.cheburWs = ws;

            ws.onmessage = function(event) {
                try {
                    var msg = JSON.parse(event.data);
                    if (msg.active_node && window.cheburActiveNodeTag !== 'auto') {
                        nodesModule.highlightActiveNode(msg.active_node, '');
                    }
                    if (msg.type === 'update_report' && msg.data) {
                        self.showUpdateNotification(msg.data);
                        self.renderUpdateReport(msg.data);
                    }
                    if (msg.type === 'diagnostic.snapshot' && msg.snapshot) {
                        renderDiagnosticSnapshot(msg.snapshot);
                    } else if ((msg.type === 'diagnostic.problem_created' || msg.type === 'diagnostic.problem_updated') && msg.problem) {
                        window.cheburProblems[msg.problem.id] = msg.problem;
                        renderProblemsCards();
                        updateBannerContent();
                    } else if (msg.type === 'diagnostic.problem_resolved' && msg.problem_id) {
                        delete window.cheburProblems[msg.problem_id];
                        renderProblemsCards();
                        updateBannerContent();
                    }
                    if (msg.type === 'upgrade_error' && msg.error) {
                        ui.addNotification(null, E('p', {}, _('Ошибка обновления: ') + msg.error), 'error');
                        var b = document.getElementById('update-notification-banner');
                        var txt = document.getElementById('update-banner-text');
                        if (b && txt) {
                            b.style.display = 'flex';
                            b.style.background = 'var(--cb-err-bg)';
                            b.style.border = '1px solid var(--cb-err-border)';
                            b.style.color = 'var(--cb-err-text)';
                            txt.innerHTML = '✖ <strong>' + _('Сбой:') + '</strong> ' + msg.error;
                        }
                    }
                } catch (e) {}
            };

            ws.onclose = function() { setTimeout(connectWebSocket, 5000); };
        }

        var diagBanner = E('div', {
            'id': 'diag-banner',
            'style': 'margin-bottom: 12px; padding: 9px 12px; border-radius: 8px; background: var(--cb-ok-bg); border: 1px solid var(--cb-ok-border); color: var(--cb-ok-text); display: flex; align-items: center; justify-content: space-between; gap: 8px;'
        }, [
            E('div', { 'id': 'diag-banner-content', 'style': 'font-size: 12.5px; font-weight: 600;' }, '● ' + _('Проверка диагностических показателей...')),
            E('button', {
                'class': 'btn cbi-button-neutral',
                'style': 'font-size: 11px; margin: 0; padding: 2px 9px; white-space: nowrap;',
                'click': function(e) {
                    e.preventDefault();
                    fetchDiagnosticsOnce();
                }
            }, _('Опросить'))
        ]);

        var problemsContainer = E('div', {
            'id': 'diag-problems-container',
            'style': 'margin-bottom: 12px; display: flex; flex-direction: column; gap: 8px;'
        });

        var updateBanner = E('div', {
            'id': 'update-notification-banner',
            'style': 'display: none; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 12px; padding: 10px 14px; border-radius: 8px; background: var(--cb-warn-bg); border: 1px solid var(--cb-warn-border); color: var(--cb-warn-text);'
        }, [
            E('span', { 'id': 'update-banner-text', 'style': 'font-size: 12.5px; font-weight: 600;' }, ''),
            E('button', {
                'class': 'btn cbi-button-action',
                'style': 'font-size: 12px; margin: 0; padding: 4px 12px; white-space: nowrap;',
                'click': function(e) {
                    e.preventDefault();
                    updateBanner.style.display = 'none';
                    if (typeof window.cheburPerformUpgrade === 'function') {
                        window.cheburPerformUpgrade(e);
                    }
                }
            }, _('Обновить сейчас'))
        ]);

        var activeServerCard = E('div', {
            'id': 'active-server-card',
            'class': 'cb-active-card'
        }, [
            E('div', { 'class': 'cb-active-left' }, [
                E('div', { 'class': 'cb-active-top' }, [
                    E('span', { 'class': 'cb-active-pill' }, _('АКТИВЕН')),
                    E('span', { 'id': 'active-server-name', 'class': 'cb-active-name' }, _('Определение...'))
                ]),
                E('span', { 'id': 'active-server-proto', 'class': 'cb-active-sub' }, _('Ожидание телеметрии ядра...'))
            ]),
            E('div', { 'class': 'cb-active-right' }, [
                E('span', { 'id': 'active-server-lat', 'style': 'font-size: 13px; font-weight: 700; color: var(--cb-warn-text); font-family: monospace;' }, '--- ms'),
                E('span', { 'id': 'active-server-badge', 'style': 'font-size: 12px; font-weight: 700; color: var(--cb-ok-text);' }, '● ' + _('Онлайн'))
            ])
        ]);

        var autoSelectCard = E('div', {
            'id': 'node-row-auto',
            'class': 'cb-auto-card',
            'style': 'display: none;',
            'click': function() {
                nodesModule.selectProxyNode('auto', syncClashDelays);
            }
        }, [
            E('div', { 'class': 'cb-node-main' }, [
                E('div', { 'class': 'cb-node-title-wrap' }, [
                    E('span', { 'class': 'cb-node-title', 'style': 'color: var(--cb-text-accent);' }, '⚡ ' + _('Автовыбор сервера (URLTest)'))
                ]),
                E('div', { 'class': 'cb-node-meta' }, [
                    E('span', {}, _('Автоматический выбор узла с наименьшей задержкой')),
                    E('span', { 'id': 'node-status-auto' }, '● ' + _('Ожидание'))
                ])
            ]),
            E('div', { 'id': 'node-lat-auto', 'class': 'cb-node-lat' }, '--- ms')
        ]);

        var searchInput = E('input', {
            'type': 'search',
            'class': 'cb-nodes-search',
            'placeholder': _('Поиск по имени или протоколу...'),
            'input': function(e) {
                currentSearchQuery = e.target.value || '';
                applyNodesFilterAndSort();
            },
            'keydown': function(e) {
                if (e.key === 'Escape') {
                    e.target.value = '';
                    currentSearchQuery = '';
                    applyNodesFilterAndSort();
                }
            }
        });

        var sortBtn = E('button', {
            'type': 'button',
            'class': 'cb-pill',
            'title': _('Сортировать по задержке'),
            'click': function() {
                sortByLatencyAsc = !sortByLatencyAsc;
                sortBtn.classList.toggle('active', sortByLatencyAsc);
                sortBtn.textContent = sortByLatencyAsc ? _('Пинг ↑') : _('Пинг ⇅');
                applyNodesFilterAndSort();
            }
        }, _('Пинг ⇅'));

        var pillsContainer = E('div', { 'class': 'cb-filter-pills' });

        function renderFilterPills(subNames) {
            pillsContainer.innerHTML = '';

            var makePill = function(label, mode, isDefaultActive) {
                var btn = E('button', {
                    'type': 'button',
                    'class': 'cb-pill' + (isDefaultActive ? ' active' : ''),
                    'click': function() {
                        currentFilterMode = mode;
                        Array.prototype.forEach.call(pillsContainer.querySelectorAll('.cb-pill[data-filter]'), function(p) {
                            p.classList.remove('active');
                        });
                        btn.classList.add('active');
                        applyNodesFilterAndSort();
                    }
                }, label);
                btn.setAttribute('data-filter', mode);
                return btn;
            };

            pillsContainer.appendChild(makePill(_('Все'), 'all', true));
            pillsContainer.appendChild(makePill(_('Онлайн'), 'online', false));

            subNames.forEach(function(sub) {
                pillsContainer.appendChild(makePill(sub, 'sub:' + sub, false));
            });

            pillsContainer.appendChild(sortBtn);
        }

        renderFilterPills([]);

        var nodesToolbar = E('div', { 'class': 'cb-nodes-toolbar' }, [
            searchInput,
            pillsContainer
        ]);

        var nodesList = E('div', {
            'id': 'chebur-nodes-list',
            'class': 'cb-node-list'
        }, [
            E('div', { 'style': 'padding: 12px; text-align: center; color: var(--cb-text-muted); font-size: 12.5px;' }, _('Загрузка списка серверов...'))
        ]);

        var nodesDetails = E('details', {
            'class': 'cbi-section cb-details',
            'style': 'margin-bottom: 14px;'
        }, [
            E('summary', {}, [
                E('div', { 'style': 'display: flex; align-items: center; gap: 8px;' }, [
                    E('span', {}, _('Все доступные серверы и переключение')),
                    E('span', {
                        'id': 'cb-nodes-visible-count',
                        'style': 'font-size: 11px; padding: 1px 7px; border-radius: 10px; background: var(--cb-badge-bg); border: 1px solid var(--cb-border); color: var(--cb-text-muted); font-weight: 600;'
                    }, '0')
                ])
            ]),
            E('div', { 'style': 'margin-top: 8px;' }, [
                autoSelectCard,
                nodesToolbar,
                nodesList
            ])
        ]);

        var viewContainer = E('div', { 'class': 'cbi-section' }, [
            diagBanner,
            problemsContainer,
            updateBanner,
            E('div', { 'class': 'cb-kpi-grid' }, [
                E('div', { 'class': 'cb-kpi-card' }, [
                    E('span', { 'class': 'cb-kpi-label' }, _('Демон:')),
                    E('span', { 'id': 'daemon-status', 'class': 'cb-kpi-value', 'style': 'color: var(--cb-text-muted);' }, '● ' + _('Проверка...'))
                ]),
                E('div', { 'class': 'cb-kpi-card' }, [
                    E('span', { 'class': 'cb-kpi-label' }, _('Канал:')),
                    E('span', { 'id': 'update-channel-badge', 'class': 'cb-kpi-value' }, this.getChannelBadge('release'))
                ]),
                E('div', { 'class': 'cb-kpi-card' }, [
                    E('span', { 'class': 'cb-kpi-label' }, _('IP:')),
                    E('span', { 'id': 'outbound-ip', 'class': 'cb-kpi-value', 'style': 'color: var(--cb-text-accent); font-family: monospace;' }, _('Определение...'))
                ]),
                E('div', { 'class': 'cb-kpi-card' }, [
                    E('span', { 'class': 'cb-kpi-label' }, _('Серверов:')),
                    E('span', { 'id': 'total-nodes', 'class': 'cb-kpi-value', 'style': 'color: var(--cb-text-main);' }, '0')
                ])
            ]),
            activeServerCard,
            nodesDetails
        ]);

        setTimeout(function() {
            var host = window.location.hostname;
            var listEl = document.getElementById('chebur-nodes-list');

            fetch('http://' + host + ':8088/api/v1/nodes', {
                headers: getAuthHeaders()
            })
            .then(function(r) { return r.json(); })
            .then(function(nodes) {
                if (!nodes || nodes.length === 0) return;

                listEl.innerHTML = '';
                var realNodesCount = 0;
                var subSet = {};

                nodes.forEach(function(node) {
                    if (!node || !node.tag) return;
                    if (node.tag === 'auto') {
                        autoSelectCard.style.display = 'flex';
                        return;
                    }

                    var idx = realNodesCount++;
                    var subMatch = node.tag.match(/^\[([^\]]+)\]/);
                    var subName = subMatch ? subMatch[1] : '';
                    if (subName) {
                        subSet[subName] = true;
                    }

                    var latText = node.latency > 0 ? (node.latency + ' ms') : _('Опрос...');
                    var statusHTML = (node.latency > 0)
                        ? '<span style="color: var(--cb-ok-text); font-weight: 600;">● ' + _('Доступен') + '</span>'
                        : '<span style="color: var(--cb-warn-text); font-weight: 600;">● ' + _('Ожидание') + '</span>';

                    var item = E('div', {
                        'id': 'node-row-' + node.tag,
                        'class': 'cb-node-item',
                        'data-idx': String(idx),
                        'data-tag': node.tag,
                        'data-sub': subName,
                        'data-search': node.tag + ' ' + (node.protocol || ''),
                        'data-latency': node.latency > 0 ? String(node.latency) : '999999',
                        'data-online': node.latency > 0 ? '1' : '0',
                        'click': function() {
                            nodesModule.selectProxyNode(node.tag, syncClashDelays);
                        }
                    }, [
                        E('div', { 'class': 'cb-node-main' }, [
                            E('div', { 'class': 'cb-node-title-wrap' }, [
                                E('span', { 'class': 'cb-node-title' }, node.tag)
                            ]),
                            E('div', { 'class': 'cb-node-meta' }, [
                                E('span', { 'class': 'node-proto-label' }, (node.protocol || 'proxy').toUpperCase()),
                                E('span', {}, '·'),
                                E('span', { 'id': 'node-status-' + node.tag, 'innerHTML': statusHTML })
                            ])
                        ]),
                        E('div', {
                            'id': 'node-lat-' + node.tag,
                            'class': 'cb-node-lat'
                        }, latText)
                    ]);

                    listEl.appendChild(item);
                });

                var countEl = document.getElementById('total-nodes');
                if (countEl) countEl.textContent = String(realNodesCount);

                renderFilterPills(Object.keys(subSet));
                applyNodesFilterAndSort();
                setTimeout(syncClashDelays, 400);
            })
            .catch(function() {});

            syncRealtimeStatus();
            fetchDiagnosticsOnce();
            checkUpdatesOnce();
            connectWebSocket();

            setInterval(syncClashDelays, 4000);
            setInterval(syncRealtimeStatus, 5000);
            setInterval(fetchDiagnosticsOnce, 4000);
        }, 250);

        return viewContainer;
    }
});