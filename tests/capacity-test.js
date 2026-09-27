import http from 'k6/http';
import { check, sleep } from 'k6';
import exec from 'k6/execution';
import { Trend } from 'k6/metrics';

const WRITE_URL = __ENV.WRITE_URL || 'http://localhost:8080/transactions';
const READ_URL = __ENV.READ_URL || 'http://localhost:8080/accounts';
const ACCOUNT_COUNT = parsePositiveInteger('ACCOUNT_COUNT', 10000);
const TOTAL_RATE = parsePositiveInteger('TOTAL_RATE', 250);
const WARMUP_DURATION = __ENV.WARMUP_DURATION || '30s';
const TEST_DURATION = __ENV.TEST_DURATION || '2m';
const TEST_DURATION_SECONDS = parseDurationSeconds(TEST_DURATION);
const PROJECTION_TIMEOUT_MS = parsePositiveInteger('PROJECTION_TIMEOUT_MS', 5000);
const READ_RATE = Math.floor(TOTAL_RATE * 0.8);
const WRITE_RATE = TOTAL_RATE - READ_RATE;
const LOAD_LEVEL = String(TOTAL_RATE);

const projectionLag = new Trend('projection_lag_ms', true);
const projectionExpectedStatuses = http.expectedStatuses(200, 404);

function arrivalScenario(rate, execName, phase, startTime, duration, endpoint) {
  return {
    executor: 'constant-arrival-rate',
    rate,
    timeUnit: '1s',
    duration,
    startTime,
    preAllocatedVUs: Math.max(10, Math.ceil(rate * 1.5)),
    maxVUs: Math.max(50, rate * 4),
    gracefulStop: '10s',
    exec: execName,
    tags: { phase, endpoint, load_level: LOAD_LEVEL },
  };
}

export const options = {
  scenarios: {
    warmup_read: arrivalScenario(READ_RATE, 'readStatement', 'warmup', '0s', WARMUP_DURATION, 'read'),
    warmup_write: arrivalScenario(WRITE_RATE, 'writeTransaction', 'warmup', '0s', WARMUP_DURATION, 'write'),
    measured_read: arrivalScenario(
      READ_RATE,
      'readStatement',
      'measure',
      WARMUP_DURATION,
      TEST_DURATION,
      'read',
    ),
    measured_write: arrivalScenario(
      WRITE_RATE,
      'writeTransaction',
      'measure',
      WARMUP_DURATION,
      TEST_DURATION,
      'write',
    ),
    projection_probe: {
      executor: 'constant-arrival-rate',
      rate: 1,
      timeUnit: '1s',
      duration: TEST_DURATION,
      startTime: WARMUP_DURATION,
      preAllocatedVUs: 2,
      maxVUs: 20,
      gracefulStop: '10s',
      exec: 'projectionProbe',
      tags: { phase: 'probe', endpoint: 'projection', load_level: LOAD_LEVEL },
    },
  },
  thresholds: {
    'http_req_duration{phase:measure,endpoint:read}': ['p(95)<500'],
    'http_req_duration{phase:measure,endpoint:write}': ['p(95)<500'],
    'http_req_failed{phase:measure,endpoint:read}': ['rate<0.01'],
    'http_req_failed{phase:measure,endpoint:write}': ['rate<0.01'],
    'http_reqs{phase:measure,endpoint:read}': [`count>=${READ_RATE * TEST_DURATION_SECONDS}`],
    'http_reqs{phase:measure,endpoint:write}': [`count>=${WRITE_RATE * TEST_DURATION_SECONDS}`],
    'dropped_iterations{scenario:measured_read}': ['count==0'],
    'dropped_iterations{scenario:measured_write}': ['count==0'],
    projection_lag_ms: ['p(95)<5000'],
    checks: ['rate>0.99'],
  },
  summaryTrendStats: ['avg', 'med', 'p(90)', 'p(95)', 'p(99)', 'max'],
};

function parsePositiveInteger(name, fallback) {
  const parsed = Number.parseInt(__ENV[name] || String(fallback), 10);
  if (!Number.isInteger(parsed) || parsed <= 0) {
    throw new Error(`${name} must be a positive integer`);
  }
  return parsed;
}

function parseDurationSeconds(value) {
  const unitSeconds = { ms: 0.001, s: 1, m: 60, h: 3600 };
  const pattern = /([0-9]+(?:\.[0-9]+)?)(ms|h|m|s)/g;
  let total = 0;
  let consumed = 0;
  let match;

  while ((match = pattern.exec(value)) !== null) {
    if (match.index !== consumed) {
      throw new Error(`unsupported TEST_DURATION: ${value}`);
    }
    total += Number.parseFloat(match[1]) * unitSeconds[match[2]];
    consumed = pattern.lastIndex;
  }
  if (consumed !== value.length || total <= 0) {
    throw new Error(`unsupported TEST_DURATION: ${value}`);
  }
  return total;
}

function randomAccount() {
  return `acc_${Math.floor(Math.random() * ACCOUNT_COUNT)}`;
}

function transactionPayload(accountID, source) {
  return JSON.stringify({
    account_id: accountID,
    amount: Math.floor(Math.random() * 50000) + 1000,
    operation: Math.random() > 0.5 ? 'CREDIT' : 'DEBIT',
    description: `Capacity test ${exec.scenario.name} ${exec.vu.idInTest} ${exec.scenario.iterationInTest}`,
    metadata: { source },
  });
}

function postTransaction(accountID, source, extraTags = {}) {
  return http.post(WRITE_URL, transactionPayload(accountID, source), {
    headers: { 'Content-Type': 'application/json' },
    tags: { name: 'POST /transactions', ...extraTags },
  });
}

export function readStatement() {
  const response = http.get(`${READ_URL}/${randomAccount()}/statement`, {
    tags: { name: 'GET /accounts/:id/statement' },
  });
  check(response, { 'read status is 200': (result) => result.status === 200 });
}

export function writeTransaction() {
  const response = postTransaction(randomAccount(), 'k6_capacity_test');
  check(response, {
    'write status is 201 or 200': (result) => result.status === 201 || result.status === 200,
  });
}

export function projectionProbe() {
  const accountID = `probe_${LOAD_LEVEL}_${exec.vu.idInTest}`;
  const writeResponse = postTransaction(accountID, 'k6_projection_probe', {
    phase: 'probe',
    endpoint: 'projection_write',
  });
  const transactionID = writeResponse.status === 200 || writeResponse.status === 201
    ? writeResponse.json('id')
    : null;

  if (!transactionID) {
    check(writeResponse, { 'projection probe write succeeded': () => false });
    return;
  }

  const startedAt = Date.now();
  const deadline = startedAt + PROJECTION_TIMEOUT_MS;
  let projected = false;
  while (Date.now() < deadline) {
    const readResponse = http.get(`${READ_URL}/${accountID}/statement`, {
      responseCallback: projectionExpectedStatuses,
      tags: {
        name: 'GET /accounts/:id/statement [projection probe]',
        phase: 'probe',
        endpoint: 'projection_read',
      },
    });
    if (readResponse.status === 200) {
      const recentTransactions = readResponse.json('recent_transactions') || [];
      if (recentTransactions.some((transaction) => transaction.id === transactionID)) {
        projected = true;
        break;
      }
    }
    sleep(0.025);
  }

  const elapsed = Date.now() - startedAt;
  projectionLag.add(elapsed, { load_level: LOAD_LEVEL });
  check(projected, { 'transaction became readable before timeout': (value) => value });
}
