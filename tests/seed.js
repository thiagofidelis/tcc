import http from 'k6/http';
import { check, sleep } from 'k6';
import exec from 'k6/execution';

const WRITE_URL = __ENV.WRITE_URL || 'http://localhost:8080/transactions';
const READ_URL = __ENV.READ_URL || 'http://localhost:8080/accounts';
const ACCOUNT_COUNT = Number.parseInt(__ENV.ACCOUNT_COUNT || '10000', 10);
const PROJECTION_TIMEOUT_SECONDS = Number.parseInt(__ENV.PROJECTION_TIMEOUT_SECONDS || '120', 10);

if (!Number.isInteger(ACCOUNT_COUNT) || ACCOUNT_COUNT <= 0) {
  throw new Error('ACCOUNT_COUNT must be a positive integer');
}
if (!Number.isInteger(PROJECTION_TIMEOUT_SECONDS) || PROJECTION_TIMEOUT_SECONDS <= 0) {
  throw new Error('PROJECTION_TIMEOUT_SECONDS must be a positive integer');
}

const writeExpectedStatuses = http.expectedStatuses(200, 201);
const projectionExpectedStatuses = http.expectedStatuses(200, 404);

export const options = {
  scenarios: {
    seed_accounts: {
      executor: 'shared-iterations',
      vus: 50,
      iterations: ACCOUNT_COUNT,
      maxDuration: '10m',
    },
  },
  thresholds: {
    'checks{phase:seed_write}': ['rate==1'],
    'checks{phase:projection}': ['rate==1'],
    http_req_failed: ['rate<0.01'],
  },
};

export default function () {
  const accountID = `acc_${exec.scenario.iterationInTest}`;
  const payload = JSON.stringify({
    account_id: accountID,
    amount: 10000,
    operation: 'CREDIT',
    description: 'Deterministic load-test seed',
    metadata: { source: 'k6_seed' },
  });

  const writeResponse = http.post(WRITE_URL, payload, {
    headers: { 'Content-Type': 'application/json' },
    responseCallback: writeExpectedStatuses,
    tags: { name: 'POST /transactions' },
  });
  const writeSucceeded = check(
    writeResponse,
    { 'seed transaction was created': (response) => response.status === 200 || response.status === 201 },
    { phase: 'seed_write' },
  );
  if (!writeSucceeded) {
    return;
  }

  const deadline = Date.now() + PROJECTION_TIMEOUT_SECONDS * 1000;
  let projected = false;

  while (Date.now() < deadline) {
    const readResponse = http.get(`${READ_URL}/${accountID}/statement`, {
      responseCallback: projectionExpectedStatuses,
      tags: { name: 'GET /accounts/:id/statement' },
    });

    if (readResponse.status === 200) {
      projected = true;
      break;
    }
    if (readResponse.status !== 404) {
      break;
    }

    sleep(0.25);
  }

  check(
    projected,
    { 'account is available for reads': (value) => value === true },
    { phase: 'projection' },
  );
}
