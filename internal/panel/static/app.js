(function () {
  'use strict';

  var page = document.body.getAttribute('data-page');
  var panelRole = document.body.getAttribute('data-role') || 'operator';
  var state = {
    generation: 0,
    controller: null,
    detailController: null,
    operationDetailController: null,
    autoTimer: null,
    eventsOffset: 0,
    eventsLimit: 50,
    operationsOffset: 0,
    operationsLimit: 50
  };

  function byId(id) {
    return document.getElementById(id);
  }

  function create(tag, className, value) {
    var node = document.createElement(tag);
    if (className) {
      node.className = className;
    }
    if (value !== undefined && value !== null) {
      node.textContent = String(value);
    }
    return node;
  }

  function clearNode(node) {
    if (!node) {
      return;
    }
    while (node.firstChild) {
      node.removeChild(node.firstChild);
    }
  }

  function textValue(value) {
    if (value === null || value === undefined || value === '') {
      return '—';
    }
    return String(value);
  }

  function formatNumber(value) {
    if (value === null || value === undefined || value === '') {
      return '—';
    }
    var number = Number(value);
    if (!Number.isFinite(number)) {
      return '—';
    }
    return number.toLocaleString('en-US');
  }

  function formatTimestamp(millis) {
    if (millis === null || millis === undefined) {
      return '—';
    }
    var number = Number(millis);
    if (!Number.isFinite(number) || number <= 0) {
      return '—';
    }
    var date = new Date(number);
    if (Number.isNaN(date.getTime())) {
      return '—';
    }
    return date.toISOString();
  }

  function formatAge(millis) {
    if (millis === null || millis === undefined) {
      return '—';
    }
    var number = Number(millis);
    if (!Number.isFinite(number)) {
      return '—';
    }
    return (number / 1000).toFixed(1) + ' s';
  }

  function badge(value, kind) {
    return create('span', 'badge badge-' + kind, value);
  }

  function stateBadge(value) {
    var stateName = textValue(value);
    var kind = 'muted';
    if (stateName === 'active' || stateName === 'released') {
      kind = 'ok';
    } else if (stateName === 'pending') {
      kind = 'warning';
    } else if (stateName === 'failed' || stateName === 'expired') {
      kind = 'error';
    }
    return badge(stateName, kind);
  }

  function setStatus(node, kind, message) {
    if (!node) {
      return;
    }
    clearNode(node);
    if (!message) {
      return;
    }
    var notice = create('div', 'notice notice-' + kind, message);
    if (kind === 'error') {
      notice.setAttribute('role', 'alert');
    }
    node.appendChild(notice);
  }

  function setLoading(node, message) {
    setStatus(node, 'loading', message);
  }

  function setUpdated(node) {
    if (node) {
      node.textContent = new Date().toISOString();
    }
  }

  function fetchJSON(url, signal) {
    var options = {
      method: 'GET',
      headers: { 'Accept': 'application/json' },
      credentials: 'same-origin',
      cache: 'no-store'
    };
    if (signal) {
      options.signal = signal;
    }
    return fetch(url, options).then(function (response) {
      return response.text().then(function (body) {
        var data = null;
        if (body) {
          try {
            data = JSON.parse(body);
          } catch (error) {
            data = null;
          }
        }
        if (!response.ok) {
          var message = 'Request failed with HTTP ' + response.status;
          if (data && (data.message || data.error)) {
            message = data.message || data.error;
          }
          var failure = new Error(message);
          failure.status = response.status;
          throw failure;
        }
        if (data === null) {
          throw new Error('Response was not valid JSON');
        }
        return data;
      });
    });
  }

  function postForm(url, values) {
    return fetch(url, {
      method: 'POST',
      headers: {
        'Accept': 'application/json',
        'Content-Type': 'application/x-www-form-urlencoded; charset=utf-8'
      },
      credentials: 'same-origin',
      cache: 'no-store',
      body: values.toString()
    }).then(function (response) {
      return response.text().then(function (body) {
        var data = null;
        if (body) {
          try {
            data = JSON.parse(body);
          } catch (error) {
            data = null;
          }
        }
        if (!response.ok) {
          var message = 'Request failed with HTTP ' + response.status;
          if (data && (data.message || data.error)) {
            message = data.message || data.error;
          }
          var failure = new Error(message);
          failure.status = response.status;
          throw failure;
        }
        if (data === null) {
          throw new Error('Response was not valid JSON');
        }
        return data;
      });
    });
  }

  function beginRequest() {
    state.generation += 1;
    if (state.controller) {
      state.controller.abort();
    }
    state.controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
    return {
      generation: state.generation,
      signal: state.controller ? state.controller.signal : undefined
    };
  }

  function isCurrent(request) {
    return request.generation === state.generation;
  }

  function handleRequestError(request, statusNode, error) {
    if (!isCurrent(request)) {
      return;
    }
    if (error && error.name === 'AbortError') {
      return;
    }
    var message = error && error.message ? error.message : 'request failed';
    setStatus(statusNode, 'error', 'Could not load data: ' + message);
  }

  function buildTable(columns, rows) {
    var wrap = create('div', 'table-wrap');
    var table = create('table', 'data-table');
    var thead = document.createElement('thead');
    var headRow = document.createElement('tr');
    columns.forEach(function (label) {
      var th = document.createElement('th');
      th.scope = 'col';
      th.textContent = label;
      headRow.appendChild(th);
    });
    thead.appendChild(headRow);
    table.appendChild(thead);
    var tbody = document.createElement('tbody');
    rows.forEach(function (cells) {
      var row = document.createElement('tr');
      cells.forEach(function (cell) {
        var td = document.createElement('td');
        if (cell && cell.nodeType) {
          td.appendChild(cell);
        } else if (cell === null || cell === undefined || cell === '') {
          td.textContent = '—';
        } else {
          td.textContent = String(cell);
        }
        row.appendChild(td);
      });
      tbody.appendChild(row);
    });
    table.appendChild(tbody);
    wrap.appendChild(table);
    return wrap;
  }

  function addKpi(grid, label, value) {
    var box = create('div', 'kpi');
    box.appendChild(create('p', 'kpi-label', label));
    var valueNode = create('p', 'kpi-value');
    if (value && value.nodeType) {
      valueNode.appendChild(value);
    } else {
      valueNode.textContent = textValue(value);
    }
    box.appendChild(valueNode);
    grid.appendChild(box);
  }

  function appendSection(container, title, description) {
    var section = create('section', 'panel-section');
    section.appendChild(create('h2', null, title));
    if (description) {
      section.appendChild(create('p', 'section-description', description));
    }
    container.appendChild(section);
    return section;
  }

  function appendDefinition(dl, label, value) {
    dl.appendChild(create('dt', null, label));
    var dd = document.createElement('dd');
    if (value && value.nodeType) {
      dd.appendChild(value);
    } else {
      dd.textContent = textValue(value);
    }
    dl.appendChild(dd);
  }

  function setupControls(refresh) {
    var button = byId('refresh-button');
    if (button) {
      button.addEventListener('click', function () {
        refresh();
      });
    }
    var auto = byId('auto-refresh');
    function stopTimer() {
      if (state.autoTimer) {
        window.clearInterval(state.autoTimer);
        state.autoTimer = null;
      }
    }
    function startTimer() {
      stopTimer();
      state.autoTimer = window.setInterval(function () {
        if (!document.hidden) {
          refresh();
        }
      }, 15000);
    }
    if (auto) {
      auto.addEventListener('change', function () {
        if (auto.checked) {
          startTimer();
          if (!document.hidden) {
            refresh();
          }
        } else {
          stopTimer();
        }
      });
    }
    document.addEventListener('visibilitychange', function () {
      if (!document.hidden && auto && auto.checked) {
        refresh();
      }
    });
    window.addEventListener('pagehide', stopTimer);
  }

  function loadOverview() {
    var statusNode = byId('page-status');
    var container = byId('overview-content');
    var request = beginRequest();
    setLoading(statusNode, 'Loading overview…');
    fetchJSON('/api/overview', request.signal).then(function (data) {
      if (!isCurrent(request)) {
        return;
      }
      setUpdated(byId('last-updated'));
      renderOverview(data, statusNode, container);
    }).catch(function (error) {
      handleRequestError(request, statusNode, error);
    });
  }

  function renderOverview(data, statusNode, container) {
    clearNode(container);
    var reasons = data.degraded_reasons || [];
    if (data.degraded) {
      setStatus(statusNode, 'warning', 'Degraded: ' + (reasons.length ? reasons.join('; ') : 'one or more signals are degraded.'));
    } else {
      setStatus(statusNode, 'ok', 'Admission and card telemetry report no degraded signals.');
    }
    var admission = data.admission || {};
    var counts = data.lease_counts || {};
    var cards = data.cards || {};
    var kpis = create('div', 'kpi-grid');
    addKpi(kpis, 'Admission', admission.ready ? badge('Ready', 'ok') : badge('Not ready', 'error'));
    addKpi(kpis, 'Live leases', formatNumber(counts.live));
    addKpi(kpis, 'Terminal leases', formatNumber(counts.terminal));
    if (cards.available && cards.summary) {
      var summary = cards.summary;
      var cardValue = summary.stale > 0
        ? badge(formatNumber(summary.stale) + ' stale', 'warning')
        : badge(formatNumber(summary.total) + ' fresh', 'ok');
      addKpi(kpis, 'Card telemetry', cardValue);
    } else {
      addKpi(kpis, 'Card telemetry', badge('Unavailable', 'muted'));
    }
    container.appendChild(kpis);

    var admissionSection = appendSection(container, 'Admission readiness', 'Probe and lease-store summary from the admission service.');
    var admissionList = create('dl', 'detail-grid');
    appendDefinition(admissionList, 'Ready', admission.ready ? badge('Ready', 'ok') : badge('Not ready', 'error'));
    appendDefinition(admissionList, 'HTTP status code', admission.status_code ? admission.status_code : '—');
    appendDefinition(admissionList, 'Detail', admission.detail || '—');
    appendDefinition(admissionList, 'Epoch', admission.epoch === undefined ? '—' : formatNumber(admission.epoch));
    appendDefinition(admissionList, 'Revision', admission.revision === undefined ? '—' : formatNumber(admission.revision));
    appendDefinition(admissionList, 'Holder', admission.holder || '—');
    appendDefinition(admissionList, 'Audit sequence', admission.audit_sequence === undefined ? '—' : formatNumber(admission.audit_sequence));
    admissionSection.appendChild(admissionList);

    var leaseSection = appendSection(container, 'Lease counts', 'Counts use all leases returned by admission GET /status.');
    var leaseTable = buildTable(
      ['Pending', 'Active', 'Live', 'Released', 'Expired', 'Failed', 'Terminal', 'Total'],
      [[
        formatNumber(counts.pending), formatNumber(counts.active), formatNumber(counts.live),
        formatNumber(counts.released), formatNumber(counts.expired), formatNumber(counts.failed),
        formatNumber(counts.terminal), formatNumber(counts.total)
      ]]
    );
    leaseSection.appendChild(leaseTable);

    var cardSection = appendSection(container, 'Card capacity summary', 'Gap is declared free memory minus measured free memory. A positive gap means the declared view overstates free capacity.');
    if (cards.available && cards.summary) {
      var cardSummary = cards.summary;
      var cardList = create('dl', 'detail-grid');
      appendDefinition(cardList, 'Cards', formatNumber(cardSummary.total));
      appendDefinition(cardList, 'Nodes', formatNumber(cardSummary.nodes));
      appendDefinition(cardList, 'Zones', formatNumber(cardSummary.zones));
      appendDefinition(cardList, 'Stale cards', cardSummary.stale > 0 ? badge(formatNumber(cardSummary.stale), 'warning') : formatNumber(cardSummary.stale));
      appendDefinition(cardList, 'Cards with positive gap', formatNumber(cardSummary.gap_positive));
      appendDefinition(cardList, 'Total gap (MiB)', formatNumber(cardSummary.gap_total_mib));
      appendDefinition(cardList, 'Live leases on cards', formatNumber(cardSummary.live_leases));
      cardSection.appendChild(cardList);
    } else {
      cardSection.appendChild(create('p', 'notice notice-' + (cards.state === 'unavailable' ? 'unavailable' : 'error'), cards.message || 'Card data is not available.'));
    }

    if (reasons.length > 0) {
      var reasonsSection = appendSection(container, 'Degraded signals');
      var list = create('ul', 'signal-list');
      reasons.forEach(function (reason) {
        list.appendChild(create('li', null, reason));
      });
      reasonsSection.appendChild(list);
    }
  }

  function readLeaseFilters() {
    return {
      state: byId('lease-state-filter') ? byId('lease-state-filter').value : '',
      card: byId('lease-card-filter') ? byId('lease-card-filter').value.trim() : '',
      node: byId('lease-node-filter') ? byId('lease-node-filter').value.trim() : ''
    };
  }

  function leaseQuery(filters) {
    var params = new URLSearchParams();
    if (filters.state) {
      params.set('state', filters.state);
    }
    if (filters.card) {
      params.set('card', filters.card);
    }
    if (filters.node) {
      params.set('node', filters.node);
    }
    var encoded = params.toString();
    return encoded ? '?' + encoded : '';
  }

  function loadLeases() {
    var statusNode = byId('page-status');
    var tableNode = byId('leases-table');
    var summaryNode = byId('leases-summary');
    var filters = readLeaseFilters();
    var request = beginRequest();
    setLoading(statusNode, 'Loading leases…');
    fetchJSON('/api/leases' + leaseQuery(filters), request.signal).then(function (data) {
      if (!isCurrent(request)) {
        return;
      }
      setUpdated(byId('last-updated'));
      clearNode(tableNode);
      var counts = data.counts || {};
      summaryNode.textContent = 'Showing ' + formatNumber(data.matched) + ' of ' + formatNumber(data.total) +
        ' leases · live: ' + formatNumber(counts.live) + ' · terminal: ' + formatNumber(counts.terminal);
      if (!data.leases || data.leases.length === 0) {
        if (data.total === 0) {
          setStatus(statusNode, 'empty', 'No leases recorded.');
        } else {
          setStatus(statusNode, 'empty', 'No leases match the current filters.');
        }
        return;
      }
      setStatus(statusNode, 'ok', '');
      var rows = data.leases.map(function (lease) {
        var detailButton = create('button', 'button button-small button-secondary', 'Details');
        detailButton.type = 'button';
        detailButton.addEventListener('click', function () {
          showLeaseDetail(lease.id);
        });
        return [
          detailButton,
          textValue(lease.id),
          stateBadge(lease.state),
          textValue(lease.pod_id),
          textValue(lease.node),
          textValue(lease.card_id),
          formatNumber(lease.slices),
          formatNumber(lease.memory_mib),
          formatTimestamp(lease.start_millis),
          formatTimestamp(lease.last_active_millis),
          textValue(lease.request_id)
        ];
      });
      tableNode.appendChild(buildTable(
        ['', 'ID', 'State', 'Pod', 'Node', 'Card', 'Slices', 'Memory (MiB)', 'Start (UTC)', 'Last active (UTC)', 'Request ID'],
        rows
      ));
    }).catch(function (error) {
      handleRequestError(request, statusNode, error);
    });
  }

  function showLeaseDetail(id) {
    var panel = byId('lease-detail');
    var content = byId('lease-detail-content');
    if (!panel || !content) {
      return;
    }
    panel.hidden = false;
    clearNode(content);
    content.appendChild(create('p', 'notice notice-loading', 'Loading lease details…'));
    if (state.detailController) {
      state.detailController.abort();
    }
    state.detailController = typeof AbortController !== 'undefined' ? new AbortController() : null;
    var controller = state.detailController;
    fetchJSON('/api/leases/' + encodeURIComponent(id), controller ? controller.signal : undefined).then(function (data) {
      if (controller && state.detailController !== controller) {
        return;
      }
      renderLeaseDetail(data.lease);
    }).catch(function (error) {
      if (controller && state.detailController !== controller) {
        return;
      }
      if (error && error.name === 'AbortError') {
        return;
      }
      clearNode(content);
      content.appendChild(create('p', 'notice notice-error', 'Could not load lease details: ' + (error && error.message ? error.message : 'request failed')));
    });
  }

  function renderLeaseDetail(lease) {
    var content = byId('lease-detail-content');
    clearNode(content);
    content.appendChild(create('p', 'detail-id', 'Lease ' + textValue(lease.id)));
    var details = create('dl', 'detail-grid');
    appendDefinition(details, 'ID', lease.id);
    appendDefinition(details, 'State', stateBadge(lease.state));
    appendDefinition(details, 'Pod ID', lease.pod_id);
    appendDefinition(details, 'Pod UID', lease.pod_uid || '—');
    appendDefinition(details, 'Pod bound (UTC)', formatTimestamp(lease.pod_bound_millis));
    appendDefinition(details, 'Node', lease.node);
    appendDefinition(details, 'Card', lease.card_id);
    appendDefinition(details, 'Device', lease.device_id || '—');
    appendDefinition(details, 'Partition', lease.partition_id || '—');
    appendDefinition(details, 'Claim ID', lease.claim_id || '—');
    appendDefinition(details, 'Claim UID', lease.claim_uid || '—');
    appendDefinition(details, 'Allocation ID', lease.allocation_id || '—');
    appendDefinition(details, 'Source', lease.source || '—');
    appendDefinition(details, 'Slices', formatNumber(lease.slices));
    appendDefinition(details, 'Memory (MiB)', formatNumber(lease.memory_mib));
    appendDefinition(details, 'Tenant', lease.tenant || '—');
    appendDefinition(details, 'Sensitive', lease.sensitive ? 'yes' : 'no');
    appendDefinition(details, 'Request ID', lease.request_id || '—');
    appendDefinition(details, 'Caller', lease.caller || '—');
    appendDefinition(details, 'Start (UTC)', formatTimestamp(lease.start_millis));
    appendDefinition(details, 'Activation (UTC)', formatTimestamp(lease.activation_millis));
    appendDefinition(details, 'Last active (UTC)', formatTimestamp(lease.last_active_millis));
    appendDefinition(details, 'End (UTC)', formatTimestamp(lease.end_millis));
    appendDefinition(details, 'Scheduled start (UTC)', formatTimestamp(lease.scheduled_start_millis));
    appendDefinition(details, 'Scheduled end (UTC)', formatTimestamp(lease.scheduled_end_millis));
    appendDefinition(details, 'Hard end (UTC)', formatTimestamp(lease.hard_end_millis));
    appendDefinition(details, 'Duration (ms)', formatNumber(lease.duration_millis));
    content.appendChild(details);

    content.appendChild(create('h3', null, 'Transition history'));
    content.appendChild(create('p', 'section-description', 'Ordered by sequence, oldest first.'));
    var history = (lease.transition_history || []).slice().sort(function (left, right) {
      return (Number(left.sequence) || 0) - (Number(right.sequence) || 0);
    });
    if (history.length === 0) {
      content.appendChild(create('p', 'notice notice-empty', 'No transition history recorded for this lease.'));
      return;
    }
    var rows = history.map(function (entry) {
      return [
        formatNumber(entry.sequence),
        formatTimestamp(entry.at_millis),
        textValue(entry.from_state),
        textValue(entry.to_state),
        textValue(entry.operation),
        textValue(entry.request_id)
      ];
    });
    content.appendChild(buildTable(
      ['Sequence', 'At (UTC)', 'From', 'To', 'Operation', 'Request ID'],
      rows
    ));
  }

  function loadCards() {
    var statusNode = byId('page-status');
    var tableNode = byId('cards-table');
    var summaryNode = byId('cards-summary');
    var request = beginRequest();
    setLoading(statusNode, 'Loading cards…');
    fetchJSON('/api/cards', request.signal).then(function (data) {
      if (!isCurrent(request)) {
        return;
      }
      setUpdated(byId('last-updated'));
      clearNode(tableNode);
      if (!data.available) {
        summaryNode.textContent = '';
        setStatus(statusNode, 'unavailable', data.message || 'The cards view is not available.');
        return;
      }
      var cards = data.cards || [];
      var summary = data.summary || {};
      summaryNode.textContent = formatNumber(summary.total) + ' cards · ' + formatNumber(summary.nodes) + ' nodes · ' +
        formatNumber(summary.zones) + ' zones · ' + formatNumber(summary.stale) + ' stale · ' +
        formatNumber(summary.gap_positive) + ' with positive gap · ' + formatNumber(summary.live_leases) + ' live leases';
      if (cards.length === 0) {
        setStatus(statusNode, 'empty', 'Admission reported no cards.');
        return;
      }
      setStatus(statusNode, 'ok', '');
      var rows = cards.map(function (card) {
        var gapCell = card.gap_mib > 0
          ? badge('+' + formatNumber(card.gap_mib), 'warning')
          : formatNumber(card.gap_mib);
        return [
          textValue(card.id),
          textValue(card.node),
          card.zone || '—',
          card.uuid || '—',
          card.pci_address || '—',
          textValue(card.form),
          formatNumber(card.used_slices) + ' / ' + formatNumber(card.slice_count),
          formatNumber(card.memory_mib),
          formatNumber(card.declared_free_mib),
          formatNumber(card.measured_free_mib),
          gapCell,
          formatNumber(card.measured_used_mib),
          formatAge(card.freshness_age_millis),
          card.stale ? badge('yes', 'warning') : badge('no', 'ok'),
          formatNumber(card.live_leases),
          card.declared_source || '—',
          formatTimestamp(card.declared_sampled_at_millis)
        ];
      });
      tableNode.appendChild(buildTable(
        [
          'Card ID', 'Node', 'Zone', 'UUID', 'PCI address', 'Form', 'Slices (used / total)', 'Memory (MiB)',
          'Declared free (MiB)', 'Measured free (MiB)', 'Gap (MiB)', 'Measured used (MiB)',
          'Freshness age (s)', 'Stale', 'Live leases', 'Declared source', 'Declared sampled (UTC)'
        ],
        rows
      ));
    }).catch(function (error) {
      handleRequestError(request, statusNode, error);
    });
  }

  function catalogFilters() {
    return {
      node: byId('catalog-node-filter') ? byId('catalog-node-filter').value.trim() : '',
      zone: byId('catalog-zone-filter') ? byId('catalog-zone-filter').value.trim() : '',
      status: byId('catalog-status-filter') ? byId('catalog-status-filter').value : ''
    };
  }

  function catalogQuery(filters) {
    var params = new URLSearchParams();
    if (filters.node) {
      params.set('node', filters.node);
    }
    if (filters.zone) {
      params.set('zone', filters.zone);
    }
    if (filters.status) {
      params.set('status', filters.status);
    }
    var encoded = params.toString();
    return encoded ? '?' + encoded : '';
  }

  function loadCatalog() {
    var statusNode = byId('page-status');
    var summaryNode = byId('catalog-summary');
    var entriesNode = byId('catalog-entries');
    var differencesNode = byId('catalog-differences');
    var request = beginRequest();
    setLoading(statusNode, 'Loading catalog reconciliation…');
    var query = catalogQuery(catalogFilters());
    fetchJSON('/api/catalog' + query, request.signal).then(function (data) {
      if (!isCurrent(request)) {
        return;
      }
      setUpdated(byId('last-updated'));
      clearNode(entriesNode);
      clearNode(differencesNode);
      if (!data.available) {
        summaryNode.textContent = '';
        setStatus(statusNode, 'unavailable', data.message || 'The catalog view is not available.');
        return;
      }
      var entries = data.entries || [];
      var differences = data.differences || [];
      var summary = data.summary || {};
      var totalEntries = typeof data.total_entries === 'number' ? data.total_entries : entries.length;
      var matchedEntries = typeof data.matched_entries === 'number' ? data.matched_entries : entries.length;
      var matchedDifferences = typeof data.matched_differences === 'number' ? data.matched_differences : differences.length;
      summaryNode.textContent = formatNumber(summary.total) + ' cards · ' +
        formatNumber(summary.ok) + ' ok · ' + formatNumber(summary.stale) + ' stale · ' +
        formatNumber(summary.missing_declared) + ' missing declared · ' +
        formatNumber(summary.missing_measured) + ' missing measured · ' +
        formatNumber(summary.conflicts) + ' conflicts · ' +
        formatNumber(summary.available_free_mib) + ' MiB available · ' +
        formatNumber(summary.positive_gap_entries) + ' positive gaps · ' +
        formatNumber(matchedDifferences) + ' differences · ' +
        'showing ' + formatNumber(entries.length) + ' of ' + formatNumber(matchedEntries) +
        ' matched entries (' + formatNumber(totalEntries) + ' total)';
      if (entries.length === 0) {
        if (totalEntries > 0 && matchedEntries === 0) {
          setStatus(statusNode, 'empty', 'No catalog entries match the current filters.');
        } else {
          setStatus(statusNode, 'empty', 'Admission reported no catalog entries.');
        }
        return;
      }
      setStatus(statusNode, 'ok', '');
      var entryRows = entries.map(function (entry) {
        var statusKind = entry.status === 'ok' ? 'ok' : (entry.status === 'conflict' ? 'error' : 'warning');
        return [
          textValue(entry.cluster),
          textValue(entry.node),
          textValue(entry.card_id),
          entry.zone || '—',
          badge(textValue(entry.status), statusKind),
          formatNumber(entry.declared_free_mib),
          formatNumber(entry.measured_free_mib),
          formatNumber(entry.gap_mib),
          formatNumber(entry.available_free_mib),
          formatNumber(entry.declared_free_slices),
          formatNumber(entry.measured_used_slices),
          formatNumber(entry.available_free_slices),
          formatNumber(entry.lease_memory_mib),
          formatNumber(entry.lease_slices),
          (entry.conflicts || []).join(', ') || '—'
        ];
      });
      entriesNode.appendChild(buildTable(
        [
          'Cluster', 'Node', 'Card ID', 'Zone', 'Status', 'Declared free (MiB)', 'Measured free (MiB)',
          'Gap (MiB)', 'Available (MiB)', 'Declared free slices', 'Measured used slices',
          'Available slices', 'Lease memory (MiB)', 'Lease slices', 'Conflicts'
        ],
        entryRows
      ));
      if (differences.length === 0) {
        differencesNode.appendChild(create('p', 'notice notice-empty', 'No differences reported.'));
        return;
      }
      var differenceRows = differences.map(function (difference) {
        var catalogValue = typeof difference.catalog === 'number' ? formatNumber(difference.catalog) : '—';
        var leaseValue = typeof difference.lease === 'number' ? formatNumber(difference.lease) : '—';
        return [
          textValue(difference.kind),
          textValue(difference.cluster),
          textValue(difference.node),
          difference.card_id || '—',
          difference.lease_id || '—',
          difference.resource || '—',
          catalogValue,
          leaseValue
        ];
      });
      differencesNode.appendChild(buildTable(
        ['Kind', 'Cluster', 'Node', 'Card', 'Lease', 'Resource', 'Catalog', 'Lease value'],
        differenceRows
      ));
    }).catch(function (error) {
      handleRequestError(request, statusNode, error);
    });
  }

  function loadTopology() {
    var statusNode = byId('page-status');
    var summaryNode = byId('topology-summary');
    var zonesNode = byId('topology-zones');
    var nodesNode = byId('topology-nodes');
    var request = beginRequest();
    setLoading(statusNode, 'Loading nodes and zones…');
    fetchJSON('/api/topology', request.signal).then(function (data) {
      if (!isCurrent(request)) {
        return;
      }
      setUpdated(byId('last-updated'));
      clearNode(zonesNode);
      clearNode(nodesNode);
      if (!data.available) {
        summaryNode.textContent = '';
        setStatus(statusNode, 'unavailable', data.message || 'The topology view is not available.');
        return;
      }
      var zones = data.zones || [];
      var nodes = data.nodes || [];
      summaryNode.textContent = formatNumber(data.node_count) + ' nodes · ' + formatNumber(data.zone_count) + ' zones';
      if (nodes.length === 0) {
        setStatus(statusNode, 'empty', 'Admission reported no cards.');
        return;
      }
      setStatus(statusNode, 'ok', '');
      var zoneRows = zones.map(function (zone) {
        return [
          textValue(zone.zone), formatNumber(zone.nodes), formatNumber(zone.cards),
          zone.stale > 0 ? badge(formatNumber(zone.stale), 'warning') : formatNumber(zone.stale),
          formatNumber(zone.gap_positive), formatNumber(zone.gap_total_mib),
          formatNumber(zone.declared_free_mib), formatNumber(zone.measured_free_mib),
          formatNumber(zone.live_leases)
        ];
      });
      zonesNode.appendChild(buildTable(
        ['Zone', 'Nodes', 'Cards', 'Stale', 'Positive gap cards', 'Total gap (MiB)', 'Declared free (MiB)', 'Measured free (MiB)', 'Live leases'],
        zoneRows
      ));
      var nodeRows = nodes.map(function (node) {
        return [
          textValue(node.node), node.zone || '—', formatNumber(node.cards),
          node.stale > 0 ? badge(formatNumber(node.stale), 'warning') : formatNumber(node.stale),
          formatNumber(node.gap_positive), formatNumber(node.gap_total_mib),
          formatNumber(node.declared_free_mib), formatNumber(node.measured_free_mib),
          formatNumber(node.live_leases)
        ];
      });
      nodesNode.appendChild(buildTable(
        ['Node', 'Zone', 'Cards', 'Stale', 'Positive gap cards', 'Total gap (MiB)', 'Declared free (MiB)', 'Measured free (MiB)', 'Live leases'],
        nodeRows
      ));
    }).catch(function (error) {
      handleRequestError(request, statusNode, error);
    });
  }

  function loadComponents() {
    var statusNode = byId('page-status');
    var tableNode = byId('components-table');
    var summaryNode = byId('components-summary');
    var request = beginRequest();
    setLoading(statusNode, 'Loading components…');
    fetchJSON('/api/components', request.signal).then(function (data) {
      if (!isCurrent(request)) {
        return;
      }
      setUpdated(byId('last-updated'));
      clearNode(tableNode);
      var components = data.components || [];
      var total = Number(data.total) || components.length;
      var ready = Number(data.ready) || 0;
      if (total === 0) {
        summaryNode.textContent = '';
        setStatus(statusNode, 'empty', 'No components are configured. Start the panel with -component name=url.');
        return;
      }
      summaryNode.textContent = ready + ' of ' + total + ' components ready';
      if (ready === total) {
        setStatus(statusNode, 'ok', 'All configured components are ready.');
      } else {
        setStatus(statusNode, 'warning', (total - ready) + ' component(s) are not ready.');
      }
      var rows = components.map(function (component) {
        return [
          textValue(component.name),
          component.ready ? badge('ready', 'ok') : badge('not ready', 'error'),
          component.status_code ? formatNumber(component.status_code) : '—',
          formatNumber(component.latency_millis),
          component.error || '—'
        ];
      });
      tableNode.appendChild(buildTable(['Component', 'Ready', 'HTTP status', 'Latency (ms)', 'Error'], rows));
    }).catch(function (error) {
      handleRequestError(request, statusNode, error);
    });
  }

  function loadEvents() {
    var statusNode = byId('page-status');
    var tableNode = byId('events-table');
    var infoNode = byId('events-page-info');
    var prevButton = byId('events-prev');
    var nextButton = byId('events-next');
    var request = beginRequest();
    setLoading(statusNode, 'Loading audit events…');
    var query = '?limit=' + encodeURIComponent(String(state.eventsLimit)) + '&offset=' + encodeURIComponent(String(state.eventsOffset));
    fetchJSON('/api/events' + query, request.signal).then(function (data) {
      if (!isCurrent(request)) {
        return;
      }
      setUpdated(byId('last-updated'));
      clearNode(tableNode);
      if (!data.available) {
        infoNode.textContent = '';
        if (prevButton) {
          prevButton.disabled = true;
        }
        if (nextButton) {
          nextButton.disabled = true;
        }
        setStatus(statusNode, 'unavailable', data.message || 'Audit events are not available.');
        return;
      }
      state.eventsOffset = Number(data.offset) || 0;
      state.eventsLimit = Number(data.limit) || state.eventsLimit;
      var events = data.events || [];
      if (prevButton) {
        prevButton.disabled = state.eventsOffset <= 0;
      }
      if (nextButton) {
        nextButton.disabled = !data.has_more;
      }
      if (events.length === 0) {
        infoNode.textContent = 'No events shown';
        setStatus(statusNode, 'empty', state.eventsOffset === 0 ? 'No audit events recorded yet.' : 'No events on this page.');
        return;
      }
      infoNode.textContent = 'Showing ' + formatNumber(state.eventsOffset + 1) + '–' +
        formatNumber(state.eventsOffset + events.length) + ' (newest first)';
      setStatus(statusNode, 'ok', '');
      var rows = events.map(function (event) {
        return [
          formatNumber(event.sequence),
          formatTimestamp(event.at_millis),
          textValue(event.kind),
          textValue(event.outcome),
          textValue(event.caller),
          textValue(event.method),
          textValue(event.request_id),
          textValue(event.lease_id),
          textValue(event.pod_id),
          textValue(event.card_id),
          textValue(event.node),
          textValue(event.state),
          textValue(event.reason),
          textValue(event.detail)
        ];
      });
      tableNode.appendChild(buildTable(
        [
          'Sequence', 'Time (UTC)', 'Kind', 'Outcome', 'Caller', 'Method', 'Request ID',
          'Lease ID', 'Pod', 'Card', 'Node', 'State', 'Reason', 'Detail'
        ],
        rows
      ));
    }).catch(function (error) {
      handleRequestError(request, statusNode, error);
    });
  }

  function initCatalog() {
    var form = byId('catalog-filters');
    if (form) {
      form.addEventListener('submit', function (event) {
        event.preventDefault();
        loadCatalog();
      });
    }
    var clearButton = byId('catalog-clear-filters');
    if (clearButton) {
      clearButton.addEventListener('click', function () {
        if (byId('catalog-node-filter')) {
          byId('catalog-node-filter').value = '';
        }
        if (byId('catalog-zone-filter')) {
          byId('catalog-zone-filter').value = '';
        }
        if (byId('catalog-status-filter')) {
          byId('catalog-status-filter').value = '';
        }
        loadCatalog();
      });
    }
    setupControls(loadCatalog);
    loadCatalog();
  }

  function operationFilterQuery() {
    var params = new URLSearchParams();
    var source = byId('operations-source-filter') ? byId('operations-source-filter').value : '';
    var status = byId('operations-status-filter') ? byId('operations-status-filter').value : '';
    if (source) {
      params.set('source', source);
    }
    if (status) {
      params.set('status', status);
    }
    params.set('limit', String(state.operationsLimit));
    params.set('offset', String(state.operationsOffset));
    return params.toString();
  }

  function formatExitStatus(value) {
    if (value === null || value === undefined) {
      return '—';
    }
    return String(value);
  }

  function loadOperations() {
    var statusNode = byId('page-status');
    var tableNode = byId('operations-table');
    var infoNode = byId('operations-page-info');
    var prevButton = byId('operations-prev');
    var nextButton = byId('operations-next');
    var request = beginRequest();
    setLoading(statusNode, 'Loading operation records…');
    fetchJSON('/api/operations?' + operationFilterQuery(), request.signal).then(function (data) {
      if (!isCurrent(request)) {
        return;
      }
      setUpdated(byId('last-updated'));
      clearNode(tableNode);
      if (!data.available) {
        infoNode.textContent = '';
        if (prevButton) {
          prevButton.disabled = true;
        }
        if (nextButton) {
          nextButton.disabled = true;
        }
        setStatus(statusNode, 'unavailable', data.message || 'Operation records are not available.');
        return;
      }
      state.operationsOffset = Number(data.offset) || 0;
      state.operationsLimit = Number(data.limit) || state.operationsLimit;
      var records = data.records || [];
      var total = Number(data.total) || 0;
      var matched = typeof data.matched === 'number' ? data.matched : total;
      if (prevButton) {
        prevButton.disabled = state.operationsOffset <= 0;
      }
      if (nextButton) {
        nextButton.disabled = state.operationsOffset + records.length >= matched;
      }
      if (records.length === 0) {
        infoNode.textContent = 'No operation records shown';
        setStatus(statusNode, 'empty', state.operationsOffset === 0 ? 'No operation records recorded yet.' : 'No operation records on this page.');
        return;
      }
      infoNode.textContent = 'Showing ' + formatNumber(state.operationsOffset + 1) + '–' +
        formatNumber(state.operationsOffset + records.length) + ' of ' + formatNumber(matched) + ' (newest first)';
      setStatus(statusNode, 'ok', '');
      var rows = records.map(function (record) {
        var detailCell;
        if (panelRole === 'viewer') {
          detailCell = '—';
        } else {
          var detailButton = create('button', 'button button-small button-secondary', 'Details');
          detailButton.type = 'button';
          detailButton.addEventListener('click', function () {
            showOperationDetail(record.id);
          });
          detailCell = detailButton;
        }
        var outputPreview = (record.output || []).slice(-1)[0] || record.error || '—';
        return [
          detailCell,
          formatTimestamp(record.started_at_millis),
          textValue(record.source),
          textValue(record.id),
          textValue(record.role),
          textValue(record.actor),
          textValue(record.action),
          textValue(record.target),
          textValue(record.status),
          formatExitStatus(record.exit_status),
          outputPreview
        ];
      });
      tableNode.appendChild(buildTable(
        ['', 'Started (UTC)', 'Source', 'ID', 'Role', 'Actor', 'Action', 'Target', 'Status', 'Exit', 'Latest output'],
        rows
      ));
    }).catch(function (error) {
      handleRequestError(request, statusNode, error);
    });
  }

  function showOperationDetail(id) {
    var panel = byId('operation-detail');
    var content = byId('operation-detail-content');
    if (!panel || !content) {
      return;
    }
    panel.hidden = false;
    clearNode(content);
    content.appendChild(create('p', 'notice notice-loading', 'Loading operation details…'));
    if (state.operationDetailController) {
      state.operationDetailController.abort();
    }
    state.operationDetailController = typeof AbortController !== 'undefined' ? new AbortController() : null;
    var controller = state.operationDetailController;
    fetchJSON('/api/operations/' + encodeURIComponent(id), controller ? controller.signal : undefined).then(function (data) {
      if (controller && state.operationDetailController !== controller) {
        return;
      }
      renderOperationDetail(data.record);
    }).catch(function (error) {
      if (controller && state.operationDetailController !== controller) {
        return;
      }
      if (error && error.name === 'AbortError') {
        return;
      }
      clearNode(content);
      content.appendChild(create('p', 'notice notice-error', 'Could not load operation details: ' + (error && error.message ? error.message : 'request failed')));
    });
  }

  function renderOperationDetail(record) {
    var content = byId('operation-detail-content');
    if (!content) {
      return;
    }
    clearNode(content);
    if (!record) {
      content.appendChild(create('p', 'notice notice-empty', 'Operation record was not returned.'));
      return;
    }
    content.appendChild(create('p', 'detail-id', 'Operation ' + textValue(record.id)));
    var details = create('dl', 'detail-grid');
    appendDefinition(details, 'ID', record.id);
    appendDefinition(details, 'Source', record.source);
    appendDefinition(details, 'Action', record.action);
    appendDefinition(details, 'Command', record.command || '—');
    appendDefinition(details, 'Request ID', record.request_id || '—');
    appendDefinition(details, 'Idempotency key', record.idempotency_key || '—');
    appendDefinition(details, 'Actor', record.actor || '—');
    appendDefinition(details, 'Role', record.role || '—');
    appendDefinition(details, 'Scope', record.scope || '—');
    appendDefinition(details, 'Target', record.target || '—');
    appendDefinition(details, 'Started (UTC)', formatTimestamp(record.started_at_millis));
    appendDefinition(details, 'Ended (UTC)', formatTimestamp(record.ended_at_millis));
    appendDefinition(details, 'Status', record.status);
    appendDefinition(details, 'Exit status', formatExitStatus(record.exit_status));
    appendDefinition(details, 'Audit sequence', record.audit_sequence ? formatNumber(record.audit_sequence) : '—');
    appendDefinition(details, 'Error', record.error || '—');
    content.appendChild(details);
    var output = record.output || [];
    content.appendChild(create('h3', null, 'Output log'));
    if (output.length === 0) {
      content.appendChild(create('p', 'notice notice-empty', 'No output log lines recorded.'));
      return;
    }
    var pre = create('pre', 'log-output', output.join('\n'));
    content.appendChild(pre);
  }

  function initOperations() {
    var form = byId('operations-filters');
    if (form) {
      form.addEventListener('submit', function (event) {
        event.preventDefault();
        state.operationsOffset = 0;
        loadOperations();
      });
    }
    var clearButton = byId('operations-clear-filters');
    if (clearButton) {
      clearButton.addEventListener('click', function () {
        if (byId('operations-source-filter')) {
          byId('operations-source-filter').value = '';
        }
        if (byId('operations-status-filter')) {
          byId('operations-status-filter').value = '';
        }
        state.operationsOffset = 0;
        loadOperations();
      });
    }
    var limitSelect = byId('operations-limit');
    if (limitSelect) {
      state.operationsLimit = parseInt(limitSelect.value, 10) || 50;
      limitSelect.addEventListener('change', function () {
        state.operationsLimit = parseInt(limitSelect.value, 10) || 50;
        state.operationsOffset = 0;
        loadOperations();
      });
    }
    var prevButton = byId('operations-prev');
    if (prevButton) {
      prevButton.addEventListener('click', function () {
        state.operationsOffset = Math.max(0, state.operationsOffset - state.operationsLimit);
        loadOperations();
      });
    }
    var nextButton = byId('operations-next');
    if (nextButton) {
      nextButton.addEventListener('click', function () {
        state.operationsOffset = state.operationsOffset + state.operationsLimit;
        loadOperations();
      });
    }
    var closeButton = byId('close-operation-detail');
    if (closeButton) {
      closeButton.addEventListener('click', function () {
        if (state.operationDetailController) {
          state.operationDetailController.abort();
        }
        var panel = byId('operation-detail');
        if (panel) {
          panel.hidden = true;
        }
      });
    }
    setupControls(loadOperations);
    loadOperations();
  }

  function buildAlertTarget(alert) {
    var details = create('dl', 'detail-grid');
    appendDefinition(details, 'Alert ID', alert.id);
    appendDefinition(details, 'Type', alert.type);
    appendDefinition(details, 'Severity', alert.severity);
    appendDefinition(details, 'Status', alert.status);
    appendDefinition(details, 'Source', alert.source);
    appendDefinition(details, 'Cluster', alert.cluster || '—');
    appendDefinition(details, 'Region', alert.region || '—');
    appendDefinition(details, 'Zone', alert.zone || '—');
    appendDefinition(details, 'Node', alert.node || '—');
    appendDefinition(details, 'Card', alert.card_id || '—');
    appendDefinition(details, 'Lease', alert.lease_id || '—');
    appendDefinition(details, 'Observed (UTC)', formatTimestamp(alert.observed_at_millis));
    appendDefinition(details, 'Runbook', alert.runbook_ref || '—');
    appendDefinition(details, 'Summary', alert.summary);
    appendDefinition(details, 'Detail', alert.detail || '—');
    return details;
  }

  function submitAlertConfirmation(previewState, statusNode, consent, confirmButton, resultNode) {
    if (!consent || !consent.checked || previewState.submitting) {
      return;
    }
    previewState.submitting = true;
    consent.disabled = true;
    confirmButton.disabled = true;
    setLoading(statusNode, 'Confirming alert…');
    var values = new URLSearchParams();
    values.set('action', previewState.handle);
    values.set('csrf_token', previewState.csrfToken);
    values.set('confirmation', 'confirm');
    postForm('/alerts/confirm', values).then(function (data) {
      if (resultNode) {
        clearNode(resultNode);
        resultNode.appendChild(create('p', 'notice notice-ok', data.message || 'Alert confirmed.'));
        var details = create('dl', 'detail-grid');
        appendDefinition(details, 'Status', data.status);
        appendDefinition(details, 'Alert ID', data.alert_id);
        appendDefinition(details, 'Idempotency key', data.idempotency_key);
        appendDefinition(details, 'Outbox state', data.outbox_state || '—');
        appendDefinition(details, 'Outbox enqueued', data.outbox_enqueued ? 'yes' : 'no');
        appendDefinition(details, 'Delivered', formatNumber(data.delivered));
        appendDefinition(details, 'Failed', formatNumber(data.failed));
        resultNode.appendChild(details);
      }
      setStatus(statusNode, 'ok', 'Alert confirmed.');
      confirmButton.textContent = 'Confirmed';
    }).catch(function (error) {
      previewState.submitting = false;
      consent.disabled = false;
      confirmButton.disabled = false;
      var message = error && error.message ? error.message : 'request failed';
      setStatus(statusNode, 'error', 'Confirmation failed: ' + message);
    });
  }

  function initAlertConfirmation() {
    var statusNode = byId('page-status');
    var previewSection = byId('confirmation-preview');
    var templateSection = byId('confirmation-template-section');
    var actionsSection = byId('confirmation-actions');
    var targetNode = byId('confirmation-target');
    var templateNode = byId('confirmation-template');
    var consent = byId('confirmation-consent');
    var confirmButton = byId('confirmation-confirm');
    var resultNode = byId('confirmation-result');
    var handle = new URLSearchParams(window.location.search).get('action') || '';
    if (!handle) {
      setStatus(statusNode, 'error', 'Missing confirmation action handle.');
      return;
    }
    var previewState = { handle: handle, csrfToken: '', submitting: false };
    setLoading(statusNode, 'Loading alert confirmation preview…');
    fetchJSON('/api/alerts/confirmation?action=' + encodeURIComponent(handle)).then(function (data) {
      var alert = data.alert || {};
      previewState.csrfToken = data.csrf_token || '';
      if (targetNode) {
        clearNode(targetNode);
        targetNode.appendChild(buildAlertTarget(alert));
      }
      if (byId('confirmation-expires')) {
        byId('confirmation-expires').textContent = formatTimestamp(data.expires_at_millis);
      }
      if (byId('confirmation-required-role')) {
        byId('confirmation-required-role').textContent = textValue(data.required_role);
      }
      if (byId('confirmation-template-version')) {
        byId('confirmation-template-version').textContent = textValue(data.template_version);
      }
      if (byId('confirmation-idempotency-key')) {
        byId('confirmation-idempotency-key').textContent = textValue(data.idempotency_key);
      }
      if (templateNode) {
        templateNode.textContent = JSON.stringify(data.template || {}, null, 2);
      }
      if (previewSection) {
        previewSection.hidden = false;
      }
      if (templateSection) {
        templateSection.hidden = false;
      }
      if (actionsSection) {
        actionsSection.hidden = false;
      }
      if (consent) {
        consent.checked = false;
        consent.disabled = false;
        consent.addEventListener('change', function () {
          if (confirmButton) {
            confirmButton.disabled = !consent.checked || previewState.submitting || !previewState.csrfToken;
          }
        });
      }
      if (confirmButton) {
        confirmButton.disabled = true;
        confirmButton.addEventListener('click', function () {
          submitAlertConfirmation(previewState, statusNode, consent, confirmButton, resultNode);
        });
      }
      setStatus(statusNode, 'ok', '');
    }).catch(function (error) {
      var message = error && error.message ? error.message : 'request failed';
      setStatus(statusNode, 'error', 'Could not load confirmation preview: ' + message);
    });
  }

  function initLeases() {
    var form = byId('lease-filters');
    if (form) {
      form.addEventListener('submit', function (event) {
        event.preventDefault();
        loadLeases();
      });
    }
    var clearButton = byId('clear-filters');
    if (clearButton) {
      clearButton.addEventListener('click', function () {
        if (byId('lease-state-filter')) {
          byId('lease-state-filter').value = '';
        }
        if (byId('lease-card-filter')) {
          byId('lease-card-filter').value = '';
        }
        if (byId('lease-node-filter')) {
          byId('lease-node-filter').value = '';
        }
        loadLeases();
      });
    }
    var closeButton = byId('close-detail');
    if (closeButton) {
      closeButton.addEventListener('click', function () {
        if (state.detailController) {
          state.detailController.abort();
        }
        var panel = byId('lease-detail');
        if (panel) {
          panel.hidden = true;
        }
      });
    }
    setupControls(loadLeases);
    loadLeases();
  }

  function initEvents() {
    var limitSelect = byId('events-limit');
    if (limitSelect) {
      state.eventsLimit = parseInt(limitSelect.value, 10) || 50;
      limitSelect.addEventListener('change', function () {
        state.eventsLimit = parseInt(limitSelect.value, 10) || 50;
        state.eventsOffset = 0;
        loadEvents();
      });
    }
    var prevButton = byId('events-prev');
    if (prevButton) {
      prevButton.addEventListener('click', function () {
        state.eventsOffset = Math.max(0, state.eventsOffset - state.eventsLimit);
        loadEvents();
      });
    }
    var nextButton = byId('events-next');
    if (nextButton) {
      nextButton.addEventListener('click', function () {
        state.eventsOffset = state.eventsOffset + state.eventsLimit;
        loadEvents();
      });
    }
    setupControls(loadEvents);
    loadEvents();
  }

  function sessionCSRFToken() {
    var meta = document.querySelector('meta[name="panel-session-csrf"]');
    return meta ? meta.getAttribute('content') : '';
  }

  function initSessionLogin() {
    var form = byId('session-login-form');
    var statusNode = byId('page-status');
    var submit = byId('session-login-submit');
    if (!form || !submit) {
      return;
    }
    form.addEventListener('submit', function (event) {
      event.preventDefault();
      var name = (byId('session-login-name').value || '').trim();
      var password = byId('session-login-password').value;
      if (!name || !password) {
        setStatus(statusNode, 'error', 'Enter the user name and password.');
        return;
      }
      submit.disabled = true;
      setLoading(statusNode, 'Logging in…');
      var values = new URLSearchParams();
      values.set('name', name);
      values.set('password', password);
      values.set('next', byId('session-login-next').value || '/overview');
      postForm('/session/login', values).then(function (data) {
        window.location.assign(data && data.next ? data.next : '/overview');
      }).catch(function (error) {
        submit.disabled = false;
        byId('session-login-password').value = '';
        setStatus(statusNode, 'error', 'Login failed: ' + (error && error.message ? error.message : 'request failed'));
      });
    });
  }

  function initSessionLogout() {
    var button = byId('session-logout');
    if (!button) {
      return;
    }
    button.addEventListener('click', function () {
      button.disabled = true;
      var values = new URLSearchParams();
      values.set('csrf_token', sessionCSRFToken());
      postForm('/session/logout', values).then(function () {
        window.location.assign('/session/login');
      }).catch(function (error) {
        button.disabled = false;
        var statusNode = byId('page-status');
        if (statusNode) {
          setStatus(statusNode, 'error', 'Logout failed: ' + (error && error.message ? error.message : 'request failed'));
        }
      });
    });
  }

  function renderBindingStatus(data) {
    var bound = !!(data && data.bound);
    if (byId('binding-state')) {
      byId('binding-state').textContent = bound ? 'bound' : 'not bound';
    }
    if (byId('binding-fingerprint')) {
      byId('binding-fingerprint').textContent = bound ? textValue(data.fingerprint) : '—';
    }
    if (byId('binding-bound-at')) {
      byId('binding-bound-at').textContent = bound ? formatTimestamp(data.bound_at_millis) : '—';
    }
    if (byId('binding-bound-by')) {
      byId('binding-bound-by').textContent = bound ? textValue(data.bound_by) : '—';
    }
    if (byId('binding-delivery')) {
      byId('binding-delivery').textContent = data && data.delivery_active
        ? 'active: confirmed alerts are sent to Feishu'
        : 'dry-run: no network delivery';
    }
  }

  function submitBinding(values, resultNode, statusNode, submitButton) {
    submitButton.disabled = true;
    setLoading(statusNode, 'Binding webhook…');
    postForm('/notify/webhook', values).then(function (data) {
      clearNode(resultNode);
      resultNode.appendChild(create('p', 'notice notice-ok', 'Webhook bound. Fingerprint ' + textValue(data.fingerprint) + '.'));
      return fetchJSON('/api/notify/webhook').then(function (status) {
        renderBindingStatus(status);
      });
    }).then(function () {
      setStatus(statusNode, 'ok', 'Webhook bound.');
    }).catch(function (error) {
      submitButton.disabled = false;
      setStatus(statusNode, 'error', 'Binding failed: ' + (error && error.message ? error.message : 'request failed'));
    });
  }

  function initNotifyBinding() {
    var statusNode = byId('page-status');
    if (!byId('binding-status')) {
      return;
    }
    var initialBoundAt = 0;
    loadBindingStatus().then(function (data) {
      initialBoundAt = data && data.bound_at_millis ? data.bound_at_millis : 0;
      renderBindingStatus(data);
    }).catch(function (error) {
      setStatus(statusNode, 'error', 'Binding status unavailable: ' + (error && error.message ? error.message : 'request failed'));
    });
    var directForm = byId('binding-direct-form');
    if (directForm) {
      directForm.addEventListener('submit', function (event) {
        event.preventDefault();
        var webhook = (byId('binding-direct-webhook').value || '').trim();
        if (!webhook) {
          setStatus(statusNode, 'error', 'Enter the webhook URL.');
          return;
        }
        var values = new URLSearchParams();
        values.set('csrf_token', sessionCSRFToken());
        values.set('webhook', webhook);
        submitBinding(values, byId('binding-direct-result'), statusNode, byId('binding-direct-submit'));
      });
    }
    var phoneForm = byId('binding-phone-form');
    if (phoneForm) {
      phoneForm.addEventListener('submit', function (event) {
        event.preventDefault();
        var webhook = (byId('binding-phone-webhook').value || '').trim();
        var code = new URLSearchParams(window.location.search).get('code') || '';
        if (!webhook || !code) {
          setStatus(statusNode, 'error', 'Open this page from the QR link and enter the webhook URL.');
          return;
        }
        var values = new URLSearchParams();
        values.set('code', code);
        values.set('webhook', webhook);
        submitBinding(values, byId('binding-phone-result'), statusNode, byId('binding-phone-submit'));
      });
    }
    var expiresNode = byId('binding-expires');
    if (expiresNode && expiresNode.getAttribute('data-expires')) {
      var expiresAt = Number(expiresNode.getAttribute('data-expires'));
      expiresNode.textContent = formatTimestamp(expiresAt);
      var poll = window.setInterval(function () {
        if (Date.now() >= expiresAt) {
          window.clearInterval(poll);
          if (byId('binding-qr-image')) {
            setStatus(statusNode, 'warning', 'The binding code expired. Reload this page for a new code.');
          }
          return;
        }
        loadBindingStatus().then(function (data) {
          renderBindingStatus(data);
          if (data && data.bound_at_millis && data.bound_at_millis !== initialBoundAt) {
            window.clearInterval(poll);
            setStatus(statusNode, 'ok', 'Webhook bound from the phone. Delivery is now active.');
          }
        }).catch(function () {
          /* keep polling until the code expires */
        });
      }, 2000);
    }
  }

  function loadBindingStatus() {
    return fetchJSON('/api/notify/webhook');
  }

  function init() {
    initSessionLogout();
    if (page === 'overview') {
      setupControls(loadOverview);
      loadOverview();
    } else if (page === 'leases') {
      initLeases();
    } else if (page === 'cards') {
      setupControls(loadCards);
      loadCards();
    } else if (page === 'catalog') {
      initCatalog();
    } else if (page === 'topology') {
      setupControls(loadTopology);
      loadTopology();
    } else if (page === 'components') {
      setupControls(loadComponents);
      loadComponents();
    } else if (page === 'events') {
      initEvents();
    } else if (page === 'operations') {
      initOperations();
    } else if (page === 'alerts-confirm') {
      initAlertConfirmation();
    } else if (page === 'session-login') {
      initSessionLogin();
    } else if (page === 'notify-bind') {
      initNotifyBinding();
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
