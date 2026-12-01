'use strict';
'require baseclass';
'require ui';
'require uci';

return baseclass.extend({
    highlightActiveNode: function(selectedTag, subResolvedTag) {
        if (!selectedTag) return;

        var isAuto = (selectedTag === 'auto' || selectedTag === 'AUTO');
        window.cheburActiveNodeTag = isAuto ? 'auto' : selectedTag;
        var targetRowId = isAuto ? 'node-row-auto' : ('node-row-' + selectedTag);

        var nameEl = document.getElementById('active-server-name');
        if (nameEl) {
            nameEl.textContent = isAuto
                ? (subResolvedTag ? ('⚡ Авто → ' + subResolvedTag) : '⚡ Автовыбор (auto)')
                : selectedTag;
        }

        var rows = document.querySelectorAll('#chebur-nodes-list .cb-node-item, #node-row-auto');
        rows.forEach(function(r) {
            r.classList.remove('is-active');
            var badge = r.querySelector('.active-node-badge');
            if (badge) badge.remove();
        });

        var activeRow = document.getElementById(targetRowId);
        if (activeRow) {
            activeRow.classList.add('is-active');

            var titleWrap = activeRow.querySelector('.cb-node-title-wrap');
            if (titleWrap && !titleWrap.querySelector('.active-node-badge')) {
                var badge = E('span', {
                    'class': 'active-node-badge'
                }, _('АКТИВЕН'));
                titleWrap.appendChild(badge);
            }
        }
    },

    updateNodeUI: function(tag, latency) {
        var rowEl = document.getElementById('node-row-' + tag);
        var latEl = document.getElementById('node-lat-' + tag);
        var statusEl = document.getElementById('node-status-' + tag);
        if (!latEl || !statusEl) return;

        if (rowEl) {
            rowEl.setAttribute('data-latency', latency > 0 ? String(latency) : '999999');
            rowEl.setAttribute('data-online', latency > 0 ? '1' : '0');
        }

        if (latency > 0) {
            latEl.textContent = latency + ' ms';
            var color = 'var(--cb-ok-text)';
            if (latency >= 450) color = 'var(--cb-err-text)';
            else if (latency >= 200) color = 'var(--cb-warn-text)';

            latEl.style.color = color;
            statusEl.innerHTML = '<span style="color: var(--cb-ok-text); font-weight: 600;">● ' + _('Доступен') + '</span>';
        } else {
            latEl.textContent = 'Timeout';
            latEl.style.color = 'var(--cb-text-muted)';
            statusEl.innerHTML = '<span style="color: var(--cb-err-text); font-weight: 600;">● ' + _('Офлайн') + '</span>';
        }

        if (tag === window.cheburActiveNodeTag || (window.cheburActiveNodeTag === 'auto' && tag === 'auto')) {
            var cardLat = document.getElementById('active-server-lat');
            var cardBadge = document.getElementById('active-server-badge');
            if (cardLat) {
                cardLat.textContent = latency > 0 ? (latency + ' ms') : 'Timeout';
                var actColor = 'var(--cb-ok-text)';
                if (latency >= 450) actColor = 'var(--cb-err-text)';
                else if (latency >= 200) actColor = 'var(--cb-warn-text)';
                cardLat.style.color = actColor;
            }
            if (cardBadge) {
                cardBadge.textContent = latency > 0 ? ('● ' + _('Доступен')) : ('● ' + _('Офлайн'));
                cardBadge.style.color = latency > 0 ? 'var(--cb-ok-text)' : 'var(--cb-err-text)';
            }
        }
    },

    selectProxyNode: function(nodeTag, onComplete) {
        var host = window.location.hostname;
        var displayName = (nodeTag === 'auto') ? _('Автовыбор') : nodeTag;
        ui.showIndicator('selecting-node', _('Переключение на %s...').format(displayName));

        var apiToken = uci.get('cheburnet', 'main', 'api_token') || '';
        var headers = { 'Content-Type': 'application/json' };
        if (apiToken) {
            headers['X-API-Token'] = apiToken;
        }

        var self = this;
        fetch('http://' + host + ':8088/api/v1/nodes/select', {
            method: 'POST',
            headers: headers,
            body: JSON.stringify({ tag: nodeTag })
        })
        .then(function(r) {
            ui.hideIndicator('selecting-node');
            if (r.ok) {
                self.highlightActiveNode(nodeTag, '');
                ui.addNotification(null, E('p', {}, _('Сервер переключен на: ') + displayName), 'info');
                if (onComplete) setTimeout(onComplete, 300);
            } else {
                throw new Error('HTTP ' + r.status);
            }
        })
        .catch(function(err) {
            ui.hideIndicator('selecting-node');
            ui.addNotification(null, E('p', {}, _('Ошибка переключения узла: ') + err), 'error');
        });
    }
});