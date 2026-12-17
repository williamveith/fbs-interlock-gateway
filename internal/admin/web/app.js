'use strict';

// =========================
// CONSTANTS
// =========================

const STATUS_REFRESH_CHECK_INTERVAL_MS = 1000;
const STATUS_CACHE_POLL_INTERVAL_MS = 3000;
const DEFAULT_STARTING_PORT = 8081;
const MIN_PORT = 8081;
const MAX_PORT = 8981;
const NOTIFICATION_DURATION_MS = 5000;
const PASSWORD_LENGTH = 32;
const PASSWORD_CHARACTERS =
    'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789';

const STATUS_HEADERS = [
    'Tool',
    'Port',
    'Shelly',
    'Enabled',
    'Connected',
    'Output',
    'Last update',
    'Error',
    'Protocol'
];

const CERTIFICATE_HEADERS = [
    'Interlock',
    'Shelly',
    'Expires',
    'Days Left',
    'Subject',
    'Last Observed',
    'Status'
];

const CONFIG_HEADERS = [
    'Enabled',
    'Tool Name',
    'Shelly Host/IP',
    'Port',
    'Switch ID',
    'Username',
    'Password',
    'Protocol',
    'Delete'
];

const TLS_CONFIG_FIELDS = [
    ['serverCAFile', 'server_ca_file'],
    ['clientCertFile', 'client_cert_file'],
    ['clientKeyFile', 'client_key_file']
];

// =========================
// APPLICATION STATE
// =========================

let config = null;
let configRevision = null;
let statusRequestInProgress = false;
let configRequestInProgress = false;
let saveRequestInProgress = false;
let completedSaves = 0;
let statusRefreshWorkflowInProgress = false;
let statusCacheIntervalID = null;

// =========================
// GENERAL HELPERS
// =========================

function getErrorMessage(error) {
    if (error instanceof Error && error.message) {
        return error.message;
    }

    return String(error);
}

function delay(milliseconds) {
    return new Promise(resolve => {
        window.setTimeout(resolve, milliseconds);
    });
}

async function readResponseText(response) {
    try {
        return (await response.text()).trim();
    } catch {
        return '';
    }
}

async function readJSONResponse(response, description) {
    if (!response.ok) {
        const responseText = await readResponseText(response);

        throw new Error(
            responseText ||
            `${description} failed with HTTP ${response.status}`
        );
    }

    try {
        return await response.json();
    } catch {
        throw new Error(`${description} returned invalid JSON`);
    }
}

function setElementText(element, value) {
    const text = String(value ?? '');

    if (element.textContent !== text) {
        element.textContent = text;
    }
}

function createCell(text = '') {
    const cell = document.createElement('td');
    cell.textContent = String(text);
    return cell;
}

function createHeaderCell(text) {
    const cell = document.createElement('th');
    cell.textContent = text;
    return cell;
}

function createHeaderRow(headers) {
    const row = document.createElement('tr');

    for (const header of headers) {
        row.appendChild(createHeaderCell(header));
    }

    return row;
}

function replaceTableWithMessage(
    table,
    headers,
    message,
    { error = false } = {}
) {
    table.replaceChildren();

    const thead = document.createElement('thead');
    thead.appendChild(createHeaderRow(headers));

    const tbody = document.createElement('tbody');
    const row = document.createElement('tr');
    const cell = document.createElement('td');

    cell.colSpan = headers.length;
    cell.textContent = message;

    if (error) {
        cell.classList.add('error');
    }

    row.appendChild(cell);
    tbody.appendChild(row);

    table.append(thead, tbody);
}

// =========================
// NOTIFICATIONS
// =========================

function getNotificationElement() {
    let notification = document.getElementById('appNotification');

    if (notification) {
        return notification;
    }

    notification = document.createElement('div');
    notification.id = 'appNotification';
    notification.setAttribute('role', 'status');
    notification.setAttribute('aria-live', 'polite');

    Object.assign(notification.style, {
        position: 'fixed',
        right: '1rem',
        bottom: '1rem',
        zIndex: '1000',
        maxWidth: '32rem',
        padding: '0.75rem 1rem',
        borderRadius: '0.4rem',
        background: '#222',
        color: '#fff',
        boxShadow: '0 0.25rem 1rem rgba(0, 0, 0, 0.25)',
        display: 'none',
        whiteSpace: 'pre-wrap'
    });

    document.body.appendChild(notification);

    return notification;
}

function notify(message, type = 'info', duration = NOTIFICATION_DURATION_MS) {
    const notification = getNotificationElement();

    const backgrounds = {
        info: '#222',
        success: '#146c2e',
        error: '#a61b1b',
        warning: '#8a5a00'
    };

    notification.textContent = String(message);
    notification.style.background = backgrounds[type] ?? backgrounds.info;
    notification.style.display = 'block';

    const existingTimeout = Number(notification.dataset.timeoutId);

    if (existingTimeout) {
        window.clearTimeout(existingTimeout);
    }

    if (duration > 0) {
        const timeoutID = window.setTimeout(() => {
            notification.style.display = 'none';
            delete notification.dataset.timeoutId;
        }, duration);

        notification.dataset.timeoutId = String(timeoutID);
    }
}

// =========================
// BUTTON STATE
// =========================

function setButtonState(button, disabled, busyText = '') {
    if (!button) {
        return;
    }

    if (!button.dataset.originalText) {
        button.dataset.originalText = button.textContent;
    }

    button.disabled = disabled;
    button.textContent = disabled && busyText
        ? busyText
        : button.dataset.originalText;
}

function getAddToolButton() {
    return document.querySelector('button[onclick="addTool()"]');
}

function getSaveConfigButton() {
    return document.querySelector('button[onclick="saveConfig()"]');
}

function getRefreshStatusButton() {
    return document.getElementById('refreshStatusButton');
}

function normalizeProtocol(value) {
    return String(value ?? '').trim().toLowerCase() === 'https'
        ? 'https'
        : 'http';
}

function normalizeLoadedConfig(loadedConfig) {
    loadedConfig.defaults ??= {};
    loadedConfig.defaults.shelly_tls ??= {};

    for (const [, field] of TLS_CONFIG_FIELDS) {
        loadedConfig.defaults.shelly_tls[field] = String(
            loadedConfig.defaults.shelly_tls[field] ?? ''
        );
    }

    for (const tool of loadedConfig.tools) {
        tool.protocol = normalizeProtocol(tool.protocol);
    }

    return loadedConfig;
}

function renderTLSConfig() {
    if (!config) {
        return;
    }

    for (const [elementID, field] of TLS_CONFIG_FIELDS) {
        const input = document.getElementById(elementID);

        if (input) {
            input.value = config.defaults.shelly_tls[field] ?? '';
        }
    }
}

function handleTLSConfigInput(event) {
    if (!config) {
        return;
    }

    const input = event.target.closest('[data-tls-field]');
    if (!input) {
        return;
    }

    config.defaults.shelly_tls[input.dataset.tlsField] = input.value;
    validateConfigInputs({ report: event.type === 'change' });
}

function enableTLSConfigEditing() {
    const container = document.getElementById('tlsSettings');

    container?.addEventListener('input', handleTLSConfigInput);
    container?.addEventListener('change', handleTLSConfigInput);
}

// =========================
// CONFIGURATION LOADING
// =========================

async function loadConfig() {
    if (configRequestInProgress) {
        return;
    }

    configRequestInProgress = true;

    const table = document.getElementById('configTable');
    const addButton = getAddToolButton();
    const saveButton = getSaveConfigButton();

    setButtonState(addButton, true, 'Loading...');
    setButtonState(saveButton, true, 'Loading...');

    replaceTableWithMessage(
        table,
        CONFIG_HEADERS,
        'Loading configuration...'
    );

    try {
        const response = await fetch('/api/config', {
            method: 'GET',
            cache: 'no-store',
            headers: {
                Accept: 'application/json'
            }
        });

        const loadedConfig = await readJSONResponse(
            response,
            'Loading configuration'
        );

        if (
            !loadedConfig ||
            typeof loadedConfig !== 'object' ||
            !Array.isArray(loadedConfig.tools)
        ) {
            throw new Error('Configuration response has an invalid structure');
        }

        configRevision = response.headers.get('X-Config-Revision');
        config = normalizeLoadedConfig(loadedConfig);
        renderTLSConfig();
        renderConfig();
    } catch (error) {
        const message = getErrorMessage(error);

        console.error('Failed to load configuration:', error);

        replaceTableWithMessage(
            table,
            CONFIG_HEADERS,
            `Unable to load configuration: ${message}`,
            { error: true }
        );

        notify(`Unable to load configuration: ${message}`, 'error', 0);
    } finally {
        configRequestInProgress = false;

        setButtonState(addButton, false);
        setButtonState(saveButton, false);
    }
}

// =========================
// STATUS LOADING
// =========================

async function loadStatus({ requestRefresh = false } = {}) {
    if (statusRequestInProgress || document.hidden) {
        return false;
    }

    statusRequestInProgress = true;
    const savesAtRequest = completedSaves;

    try {
        const endpoint = requestRefresh
            ? '/api/status?refresh=1'
            : '/api/status';

        const response = await fetch(endpoint, {
            method: 'GET',
            cache: 'no-store',
            headers: {
                Accept: 'application/json'
            }
        });

        const refreshInProgress =
            response.headers.get(
                'X-Status-Refresh-In-Progress'
            ) === 'true';

        const rows = await readJSONResponse(
            response,
            'Loading live status'
        );

        if (!Array.isArray(rows)) {
            throw new Error(
                'Status response has an invalid structure'
            );
        }

        // A poll started before the last save can carry an obsolete header.
        if (savesAtRequest === completedSaves) {
            document.getElementById('restartNotice').hidden =
                response.headers.get('X-Restart-Required') !== 'true';
        }
        renderStatus(rows);
        renderCertificates(rows);
        return refreshInProgress;
    } catch (error) {
        const message = getErrorMessage(error);

        console.error('Failed to load live status:', error);
        renderStatusError(
            `Unable to load live status: ${message}`
        );
        renderCertificatesError(`Unable to load certificate status: ${message}`);

        return false;
    } finally {
        statusRequestInProgress = false;
    }
}

async function refreshStatus() {
    if (
        statusRefreshWorkflowInProgress ||
        document.hidden
    ) {
        return;
    }

    statusRefreshWorkflowInProgress = true;

    const button = getRefreshStatusButton();
    setButtonState(button, true, 'Refreshing...');

    try {
        let refreshInProgress = await loadStatus({
            requestRefresh: true
        });

        while (refreshInProgress && !document.hidden) {
            await delay(STATUS_REFRESH_CHECK_INTERVAL_MS);
            refreshInProgress = await loadStatus();
        }
    } finally {
        statusRefreshWorkflowInProgress = false;
        setButtonState(button, false);
    }
}

// =========================
// STATUS TABLE
// =========================

function initializeStatusTable() {
    const table = document.getElementById('statusTable');

    if (
        table.tHead &&
        table.tHead.rows.length === 1 &&
        table.tBodies.length === 1
    ) {
        return table.tBodies[0];
    }

    table.replaceChildren();

    const thead = document.createElement('thead');
    thead.appendChild(createHeaderRow(STATUS_HEADERS));

    const tbody = document.createElement('tbody');

    table.append(thead, tbody);

    return tbody;
}

function getStatusRowKey(row) {
    // Gateway ports are validated as unique, making the port a stable row key.
    return String(row.port);
}

function createStatusRow(key) {
    const row = document.createElement('tr');
    row.dataset.statusKey = key;

    for (let index = 0; index < STATUS_HEADERS.length; index += 1) {
        row.appendChild(document.createElement('td'));
    }

    return row;
}

const timestampFormat = new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'medium'
});

function formatTimestamp(value) {
    if (!value) {
        return '—';
    }
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? 'Unknown' : timestampFormat.format(date);
}

function outputPresentation(status) {
    if (!status.enabled) {
        return { label: 'Disabled', tone: 'muted', connection: '—' };
    }
    if (status.output_source === 'not_observed') {
        return { label: 'Not observed', tone: 'muted', connection: '—' };
    }
    if (status.output_source === 'fallback') {
        return { label: 'Unknown (fallback reported)', tone: 'warning', connection: 'no' };
    }

    const acknowledged = status.output_source === 'acknowledged';
    if (!status.connected || typeof status.output !== 'boolean' ||
        (!acknowledged && status.output_source !== 'observed') ||
        !status.updated_at || typeof status.output_stale !== 'boolean') {
        return { label: 'Unknown', tone: 'warning', connection: '—' };
    }

    const state = status.output ? 'On' : 'Off';
    if (status.output_stale) {
        return {
            label: acknowledged ? `${state} (last acknowledged)` : `${state} (last known)`,
            tone: 'muted',
            connection: '—'
        };
    }
    if (acknowledged) {
        return { label: `${state} (acknowledged)`, tone: 'acknowledged', connection: 'yes' };
    }
    return { label: state, tone: status.output ? 'on' : 'off', connection: 'yes' };
}

function updateStatusRow(tableRow, status) {
    const cells = tableRow.cells;

    const output = outputPresentation(status);
    // The placeholder is already explained in Output. Reserve errors for failures.
    const errorMessage = status.output_source === 'not_observed'
        ? ''
        : String(status.error ?? '');

    setElementText(cells[0], status.interlock_name);
    setElementText(cells[1], status.port);
    setElementText(cells[2], status.ip);
    setElementText(cells[3], status.enabled ? 'yes' : 'no');
    setElementText(cells[4], output.connection);
    setElementText(cells[5], output.label);
    if (cells[5].className !== output.tone) {
        cells[5].className = output.tone;
    }
    setElementText(cells[6], formatTimestamp(status.updated_at));
    setElementText(cells[7], errorMessage);
    setElementText(cells[8], normalizeProtocol(status.protocol));

    cells[7].classList.toggle(
        'error',
        errorMessage.length > 0
    );
}

function renderStatus(rows) {
    const tbody = initializeStatusTable();

    const existingRows = new Map();

    for (const row of tbody.rows) {
        if (row.dataset.statusKey) {
            existingRows.set(row.dataset.statusKey, row);
        }
    }

    let insertionPoint = tbody.firstElementChild;

    for (const status of rows) {
        const key = getStatusRowKey(status);

        let tableRow = existingRows.get(key);

        if (tableRow) {
            existingRows.delete(key);
        } else {
            tableRow = createStatusRow(key);
        }

        updateStatusRow(tableRow, status);

        // Insert new rows and preserve the order returned by the API.
        if (tableRow !== insertionPoint) {
            tbody.insertBefore(tableRow, insertionPoint);
        }

        insertionPoint = tableRow.nextElementSibling;
    }

    for (const staleRow of existingRows.values()) {
        staleRow.remove();
    }

    if (rows.length === 0) {
        const emptyRow = document.createElement('tr');
        emptyRow.dataset.emptyStatusRow = 'true';

        const cell = createCell('No tools configured.');
        cell.colSpan = STATUS_HEADERS.length;

        emptyRow.appendChild(cell);
        tbody.appendChild(emptyRow);
    } else {
        tbody
            .querySelectorAll('[data-empty-status-row="true"]')
            .forEach(row => row.remove());
    }
}

function renderStatusError(message) {
    const tbody = initializeStatusTable();

    tbody.replaceChildren();

    const row = document.createElement('tr');
    const cell = createCell(message);

    cell.colSpan = STATUS_HEADERS.length;
    cell.classList.add('error');

    row.appendChild(cell);
    tbody.appendChild(row);
}

// =========================
// CERTIFICATES (PASSIVE DATA FROM /api/status)
// =========================

function certificateLabel(state) {
    switch (state) {
        case 'valid': return 'Valid';
        case 'expiring_soon': return 'Expiring soon';
        case 'expired': return 'Expired';
        case 'not_yet_valid': return 'Not yet valid';
        case 'not_applicable': return 'Not applicable (HTTP)';
        default: return 'Unknown';
    }
}

function renderCertificates(rows) {
    const table = document.getElementById('certificateTable');
    if (!table) {
        return;
    }
    table.replaceChildren();
    const thead = document.createElement('thead');
    thead.appendChild(createHeaderRow(CERTIFICATE_HEADERS));
    const tbody = document.createElement('tbody');

    for (const row of rows) {
        const cert = row.certificate ?? { state: 'unknown' };
        const tr = document.createElement('tr');
        const remaining = typeof cert.days_remaining === 'number'
            ? String(cert.days_remaining)
            : '—';
        const fields = [
            row.interlock_name,
            row.ip,
            formatTimestamp(cert.not_after),
            remaining,
            cert.subject || '—',
            formatTimestamp(cert.observed_at),
            certificateLabel(cert.state)
        ];
        for (const field of fields) {
            tr.appendChild(createCell(field));
        }
        tr.cells[6].classList.toggle('certificate-warning',
            cert.state === 'expiring_soon' || cert.state === 'not_yet_valid');
        tr.cells[6].classList.toggle('error', cert.state === 'expired');
        tbody.appendChild(tr);
    }

    if (rows.length === 0) {
        const tr = document.createElement('tr');
        const td = createCell('No interlocks configured.');
        td.colSpan = CERTIFICATE_HEADERS.length;
        tr.appendChild(td);
        tbody.appendChild(tr);
    }
    table.append(thead, tbody);
}

function renderCertificatesError(message) {
    const table = document.getElementById('certificateTable');
    if (table) {
        replaceTableWithMessage(table, CERTIFICATE_HEADERS, message, { error: true });
    }
}

// =========================
// CONFIGURATION TABLE
// =========================

function createInput({
    type = 'text',
    value = '',
    checked = false,
    required = false,
    min = null,
    max = null,
    field,
    unique = false,
    index
}) {
    const input = document.createElement('input');

    input.type = type;
    input.dataset.field = field;
    input.dataset.index = String(index);

    if (type === 'checkbox') {
        input.checked = Boolean(checked);
    } else {
        input.value = value ?? '';
    }

    if (required) {
        input.required = true;
    }

    if (min !== null) {
        input.min = String(min);
    }

    if (max !== null) {
        input.max = String(max);
    }

    if (unique) {
        input.dataset.unique = field;
    }

    return input;
}

function createProtocolInput(value, index) {
    const input = createInput({
        type: 'text',
        value: normalizeProtocol(value),
        required: true,
        field: 'protocol',
        index
    });

    input.setAttribute('list', 'protocolOptions');
    input.setAttribute('pattern', 'https?');
    input.setAttribute('aria-label', 'Shelly protocol');
    input.autocomplete = 'off';
    input.spellcheck = false;

    return input;
}

function createConfigRow(tool, index) {
    const row = document.createElement('tr');
    row.dataset.index = String(index);

    const enabledCell = document.createElement('td');
    enabledCell.appendChild(createInput({
        type: 'checkbox',
        checked: tool.enabled,
        field: 'enabled',
        index
    }));

    const nameCell = document.createElement('td');
    nameCell.appendChild(createInput({
        value: tool.interlock_name,
        field: 'interlock_name',
        unique: true,
        required: true,
        index
    }));

    const protocolCell = document.createElement('td');
    protocolCell.appendChild(createProtocolInput(
        tool.protocol,
        index
    ));

    const ipCell = document.createElement('td');
    ipCell.appendChild(createInput({
        value: tool.ip,
        field: 'ip',
        unique: true,
        required: true,
        index
    }));

    const portCell = document.createElement('td');
    portCell.appendChild(createInput({
        type: 'number',
        value: tool.port,
        field: 'port',
        unique: true,
        required: true,
        min: MIN_PORT,
        max: MAX_PORT,
        index
    }));

    const switchIDCell = document.createElement('td');
    const switchID = createInput({
        value: tool.switch_id,
        field: 'switch_id',
        required: true,
        index
    });
    switchID.inputMode = 'numeric';
    switchIDCell.appendChild(switchID);

    const usernameCell = document.createElement('td');
    usernameCell.appendChild(createInput({
        value: tool.username ?? '',
        field: 'username',
        index
    }));

    const passwordCell = document.createElement('td');

    const passwordWrapper = document.createElement('div');

    Object.assign(passwordWrapper.style, {
        position: 'relative',
        display: 'inline-block',
        width: '100%'
    });

    const passwordInput = createInput({
        type: 'password',
        value: '',
        field: 'password',
        index
    });

    passwordInput.placeholder = tool.password_set
        ? 'Password Set'
        : 'No Password Set';

    passwordInput.autocomplete = 'new-password';
    passwordInput.minLength = PASSWORD_LENGTH;
    passwordInput.maxLength = PASSWORD_LENGTH;
    passwordInput.pattern = '[A-Za-z0-9]{32}';
    passwordInput.spellcheck = false;

    Object.assign(passwordInput.style, {
        width: '100%',
        boxSizing: 'border-box',
        paddingRight: '2.25rem'
    });

    const svgNS = 'http://www.w3.org/2000/svg';

    const generatePasswordIcon = document.createElementNS(svgNS, 'svg');

    generatePasswordIcon.classList.add('generate-password-icon');
    generatePasswordIcon.dataset.index = String(index);

    generatePasswordIcon.setAttribute('width', '20');
    generatePasswordIcon.setAttribute('height', '20');
    generatePasswordIcon.setAttribute('viewBox', '0 0 24 24');
    generatePasswordIcon.setAttribute('fill', 'none');
    generatePasswordIcon.setAttribute('stroke', 'currentColor');
    generatePasswordIcon.setAttribute('stroke-width', '2');
    generatePasswordIcon.setAttribute('stroke-linecap', 'round');
    generatePasswordIcon.setAttribute('stroke-linejoin', 'round');
    generatePasswordIcon.setAttribute(
        'aria-label',
        'Generate password'
    );
    generatePasswordIcon.setAttribute(
        'title',
        'Generate 32-character password'
    );

    Object.assign(generatePasswordIcon.style, {
        position: 'absolute',
        top: '50%',
        right: '10px',
        transform: 'translateY(-50%)',
        cursor: 'pointer'
    });

    const circle = document.createElementNS(svgNS, 'circle');
    circle.setAttribute('cx', '12');
    circle.setAttribute('cy', '12');
    circle.setAttribute('r', '10');

    const verticalLine = document.createElementNS(svgNS, 'line');
    verticalLine.setAttribute('x1', '12');
    verticalLine.setAttribute('y1', '8');
    verticalLine.setAttribute('x2', '12');
    verticalLine.setAttribute('y2', '16');

    const horizontalLine = document.createElementNS(svgNS, 'line');
    horizontalLine.setAttribute('x1', '8');
    horizontalLine.setAttribute('y1', '12');
    horizontalLine.setAttribute('x2', '16');
    horizontalLine.setAttribute('y2', '12');

    generatePasswordIcon.append(
        circle,
        verticalLine,
        horizontalLine
    );

    passwordWrapper.append(
        passwordInput,
        generatePasswordIcon
    );

    passwordCell.appendChild(passwordWrapper);

    const deleteCell = document.createElement('td');
    deleteCell.style.textAlign = 'center';

    const deleteTrigger = document.createElement('span');
    deleteTrigger.className = 'glyph delete-trigger';
    deleteTrigger.dataset.index = String(index);
    deleteTrigger.innerHTML = '&osol;';

    deleteCell.appendChild(deleteTrigger);

    row.append(
        enabledCell,
        nameCell,
        ipCell,
        portCell,
        switchIDCell,
        usernameCell,
        passwordCell,
        protocolCell,
        deleteCell
    );

    return row;
}

function renderConfig() {
    const table = document.getElementById('configTable');

    table.replaceChildren();

    const thead = document.createElement('thead');
    thead.appendChild(createHeaderRow(CONFIG_HEADERS));

    const tbody = document.createElement('tbody');

    for (let index = 0; index < config.tools.length; index += 1) {
        tbody.appendChild(createConfigRow(config.tools[index], index));
    }

    if (config.tools.length === 0) {
        const row = document.createElement('tr');
        const cell = createCell('No tools configured.');

        cell.colSpan = CONFIG_HEADERS.length;

        row.appendChild(cell);
        tbody.appendChild(row);
    }

    table.append(thead, tbody);

    validateConfigInputs();
}

// =========================
// CONFIGURATION EDITING
// =========================

function parseSwitchID(value) {
    const id = Number(value);
    return /^[0-9]+$/.test(value) && Number.isSafeInteger(id) ? id : null;
}

function parseInputValue(input) {
    switch (input.dataset.field) {
        case 'enabled':
            return input.checked;

        case 'switch_id':
            // Keep incomplete edits distinct from an explicitly selected zero.
            return parseSwitchID(input.value);

        case 'port':
            return input.value === ''
                ? 0
                : Number(input.value);

        case 'interlock_name':
        case 'ip':
            return input.value.trim();

        case 'protocol':
            return input.value.trim().toLowerCase();

        case 'username':
            return input.value === ''
                ? null
                : input.value;

        case 'password':
            return input.value === ''
                ? null
                : input.value;

        default:
            return input.value;
    }
}

function handleConfigInput(event) {
    const input = event.target.closest(
        'input[data-field], select[data-field]'
    );

    if (!input || !config) {
        return;
    }

    const index = Number(input.dataset.index);
    const field = input.dataset.field;
    const tool = config.tools[index];

    if (!tool || !field) {
        return;
    }

    tool[field] = parseInputValue(input);

    if (field === 'password') {
        tool.password_set = input.value !== '';
        tool.clear_password = false;
    }

    if (
        input.dataset.unique ||
        field === 'switch_id' ||
        field === 'enabled' ||
        field === 'protocol'
    ) {
        validateConfigInputs({
            report: event.type === 'change'
        });
    }
}

function handleGeneratePassword(index) {
    if (!Number.isInteger(index) || !config?.tools[index]) {
        return;
    }

    const passwordInput = document.querySelector(
        `#configTable input[data-field="password"]` +
        `[data-index="${index}"]`
    );

    if (!passwordInput) {
        return;
    }

    const password = generatePassword();
    const tool = config.tools[index];

    passwordInput.value = password;

    tool.password = password;
    tool.password_set = true;
    tool.clear_password = false;

    validateConfigInputs();

    passwordInput.focus();
    passwordInput.select();
}

function handleConfigClick(event) {
    if (!config) {
        return;
    }

    const generatePasswordIcon = event.target.closest(
        '.generate-password-icon'
    );

    if (generatePasswordIcon) {
        handleGeneratePassword(
            Number(generatePasswordIcon.dataset.index)
        );
        return;
    }

    const deleteButton = event.target.closest('.delete-trigger');

    if (!deleteButton) {
        return;
    }

    const index = Number(deleteButton.dataset.index);

    if (!Number.isInteger(index) || !config.tools[index]) {
        return;
    }

    config.tools.splice(index, 1);
    renderConfig();
}

function enableConfigEventDelegation() {
    const table = document.getElementById('configTable');

    table.addEventListener('input', handleConfigInput);
    table.addEventListener('change', handleConfigInput);
    table.addEventListener('click', handleConfigClick);
}

function generatePassword() {
    const characterCount = PASSWORD_CHARACTERS.length;
    const unbiasedLimit = Math.floor(256 / characterCount) * characterCount;

    let password = '';

    while (password.length < PASSWORD_LENGTH) {
        const randomBytes = new Uint8Array(
            (PASSWORD_LENGTH - password.length) * 2
        );

        crypto.getRandomValues(randomBytes);

        for (const value of randomBytes) {
            if (value >= unbiasedLimit) {
                continue;
            }

            password += PASSWORD_CHARACTERS[value % characterCount];

            if (password.length === PASSWORD_LENGTH) {
                break;
            }
        }
    }

    return password;
}

// =========================
// ADDING TOOLS
// =========================

function getNextFreePort(ports) {
    const validPorts = ports
        .map(Number)
        .filter(port =>
            Number.isInteger(port) &&
            port >= MIN_PORT &&
            port <= MAX_PORT
        );

    if (validPorts.length === 0) {
        return DEFAULT_STARTING_PORT;
    }

    const uniquePorts = [...new Set(validPorts)]
        .sort((a, b) => a - b);

    let candidate = DEFAULT_STARTING_PORT;

    for (const port of uniquePorts) {
        if (port < candidate) {
            continue;
        }

        if (port === candidate) {
            candidate += 1;
            continue;
        }

        if (port > candidate) {
            break;
        }
    }

    if (candidate > MAX_PORT) {
        throw new Error('No free TCP port is available');
    }

    return candidate;
}

function addTool() {
    if (!config || saveRequestInProgress) {
        notify('Configuration has not finished loading.', 'warning');
        return;
    }

    try {
        const nextPort = getNextFreePort(
            config.tools.map(tool => tool.port)
        );

        config.tools.push({
            interlock_name: '',
            ip: '',
            protocol: 'http',
            port: nextPort,
            switch_id: null,
            username: null,
            password: null,
            password_set: false,
            clear_password: false,
            enabled: true
        });

        renderConfig();

        const newIndex = config.tools.length - 1;
        const newInput = document.querySelector(
            `#configTable input[data-field="interlock_name"]` +
            `[data-index="${newIndex}"]`
        );

        newInput?.focus();
    } catch (error) {
        const message = getErrorMessage(error);

        console.error('Failed to add tool:', error);
        notify(message, 'error');
    }
}

// =========================
// VALIDATION
// =========================

function normalizeUniqueValue(field, value) {
    const normalized = String(value).trim();

    return field === 'port'
        ? normalized
        : normalized.toLowerCase();
}

function validateTLSConfigInputs() {
    const tlsRequired = config?.tools.some(tool =>
        normalizeProtocol(tool.protocol) === 'https'
    ) || TLS_CONFIG_FIELDS.some(([id]) => document.getElementById(id)?.value.trim());

    let firstInvalid = null;

    for (const [elementID] of TLS_CONFIG_FIELDS) {
        const input = document.getElementById(elementID);
        if (!input) {
            continue;
        }

        const message = tlsRequired && input.value.trim() === ''
            ? 'Provide all three TLS paths when using HTTPS or configuring any TLS file.'
            : '';

        input.setCustomValidity(message);

        if (!input.checkValidity() && !firstInvalid) {
            firstInvalid = input;
        }
    }

    return firstInvalid;
}

function validateConfigInputs({ report = false } = {}) {
    const table = document.getElementById('configTable');
    const fields = ['interlock_name', 'ip', 'port'];

    let firstInvalid = null;

    for (const field of fields) {
        const inputs = [
            ...table.querySelectorAll(
                `[data-unique="${field}"]`
            )
        ];

        const counts = new Map();

        for (const input of inputs) {
            const value = normalizeUniqueValue(field, input.value);

            if (value !== '') {
                counts.set(value, (counts.get(value) ?? 0) + 1);
            }
        }

        for (const input of inputs) {
            const value = normalizeUniqueValue(field, input.value);

            let message = '';

            if (value === '') {
                message = 'This field is required.';
            } else if (
                field === 'port' &&
                (
                    !Number.isInteger(Number(value)) ||
                    Number(value) < MIN_PORT ||
                    Number(value) > MAX_PORT
                )
            ) {
                message = `Port must be between ${MIN_PORT} and ${MAX_PORT}.`;
            } else if ((counts.get(value) ?? 0) > 1) {
                const label = {
                    interlock_name: 'Tool name',
                    ip: 'Shelly host/IP',
                    port: 'Port'
                }[field];

                message = `${label} must be unique.`;
            }

            input.setCustomValidity(message);

            if (!input.checkValidity() && !firstInvalid) {
                firstInvalid = input;
            }
        }
    }

    for (const input of table.querySelectorAll('[data-field="switch_id"]')) {
        const id = parseSwitchID(input.value);
        input.setCustomValidity(id === null ? 'Enter a nonnegative whole switch ID, including 0 if intended.' : '');
        if (!input.checkValidity() && !firstInvalid) {
            firstInvalid = input;
        }
    }

    const passwordInputs = [
        ...table.querySelectorAll('[data-field="password"]')
    ];

    for (const input of passwordInputs) {
        const value = input.value;

        const message =
            value === '' || /^[A-Za-z0-9]{32}$/.test(value)
                ? ''
                : 'Password must be exactly 32 alphanumeric characters.';

        input.setCustomValidity(message);

        if (!input.checkValidity() && !firstInvalid) {
            firstInvalid = input;
        }
    }

    const protocolInputs = [
        ...table.querySelectorAll('[data-field="protocol"]')
    ];

    for (const input of protocolInputs) {
        const protocol = input.value.trim().toLowerCase();
        const message = protocol === 'http' || protocol === 'https'
            ? ''
            : 'Protocol must be http or https.';

        input.setCustomValidity(message);

        if (!input.checkValidity() && !firstInvalid) {
            firstInvalid = input;
        }
    }

    const tlsInvalid = validateTLSConfigInputs();

    if (!firstInvalid) {
        firstInvalid = tlsInvalid;
    }

    if (report && firstInvalid) {
        firstInvalid.closest('details')?.setAttribute('open', '');
        firstInvalid.focus();
        firstInvalid.reportValidity();
    }

    return firstInvalid === null;
}

// =========================
// SAVING CONFIGURATION
// =========================

async function saveConfig() {
    if (!config) {
        notify('Configuration has not loaded.', 'warning');
        return;
    }

    if (saveRequestInProgress) {
        return;
    }

    if (!configRevision) {
        notify('Missing configuration revision. Reload the page before saving.', 'error', 0);
        return;
    }

    if (!validateConfigInputs({ report: true })) {
        notify(
            'Correct the highlighted configuration fields before saving.',
            'warning'
        );
        return;
    }

    saveRequestInProgress = true;

    const addButton = getAddToolButton();
    const saveButton = getSaveConfigButton();

    setButtonState(addButton, true);
    setButtonState(saveButton, true, 'Saving...');
    let saved = false;

    try {
        const response = await fetch('/api/config', {
            method: 'PUT',
            cache: 'no-store',
            headers: {
                'Content-Type': 'application/json',
                'X-Config-Revision': configRevision,
                Accept: 'application/json'
            },
            body: JSON.stringify(config)
        });

        const result = await readJSONResponse(
            response,
            'Saving configuration'
        );
        configRevision = response.headers.get('X-Config-Revision');

        saved = true;
        completedSaves++;
        document.getElementById('restartNotice').hidden = !result.restart_required;
        if (!result.restart_required) {
            notify('Configuration saved.', 'success');
            return;
        }

        notify(
            'Configuration saved. Restarting gateway...',
            'info',
            0
        );

        const restartResponse = await fetch('/api/restart', {
            method: 'POST',
            cache: 'no-store',
            headers: {
                Accept: 'application/json'
            }
        });

        await readJSONResponse(
            restartResponse,
            'Restarting gateway'
        );

        notify(
            'Restart requested. Refresh the page after the gateway restarts.',
            'success'
        );
    } catch (error) {
        const message = getErrorMessage(error);

        const failure = saved
            ? 'Configuration saved. Could not confirm the restart request'
            : 'Failed to save configuration';
        console.error(failure, error);
        notify(`${failure}: ${message}`, 'error', saved ? NOTIFICATION_DURATION_MS : 0);
    } finally {
        saveRequestInProgress = false;

        setButtonState(addButton, false);
        setButtonState(saveButton, false);
    }
}

// =========================
// PASSIVE STATUS UPDATES
// =========================

function startStatusCachePolling() {
    if (statusCacheIntervalID !== null) {
        window.clearInterval(statusCacheIntervalID);
    }

    statusCacheIntervalID = window.setInterval(() => {
        if (
            document.hidden ||
            statusRefreshWorkflowInProgress
        ) {
            return;
        }

        void loadStatus();
    }, STATUS_CACHE_POLL_INTERVAL_MS);
}

function handleVisibilityChange() {
    if (
        !document.hidden &&
        !statusRefreshWorkflowInProgress
    ) {
        void loadStatus();
    }
}

// =========================
// INITIALIZATION
// =========================

async function initialize() {
    enableConfigEventDelegation();
    enableTLSConfigEditing();

    document.addEventListener(
        'visibilitychange',
        handleVisibilityChange
    );

    await Promise.allSettled([
        loadConfig(),
        refreshStatus()
    ]);

    startStatusCachePolling();
}

void initialize();