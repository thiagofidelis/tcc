import http from 'k6/http';
import { check, sleep } from 'k6';
import { randomString } from 'https://jslib.k6.io/k6-utils/1.2.0/index.js';

export const options = {
  scenarios: {
    read_heavy: {
      executor: 'ramping-vus',
      startVUs: 0,
      stages: [
        { duration: '30s', target: 200 },
        { duration: '2m', target: 200 },
        { duration: '30s', target: 0 },
      ],
      exec: 'read_statement',
    },
    write_heavy: {
      executor: 'ramping-vus',
      startVUs: 0,
      stages: [
        { duration: '30s', target: 50 },
        { duration: '2m', target: 50 },
        { duration: '30s', target: 0 },
      ],
      exec: 'write_transaction',
    },
  },
  thresholds: {
    'http_req_duration': ['p(95)<500'],
    'http_req_failed': ['rate<0.01'],
  },
};

const WRITE_URL = __ENV.WRITE_URL || 'http://localhost:8080/transactions';
const READ_URL = __ENV.READ_URL || 'http://localhost:8080/accounts';
const ACCOUNT_COUNT = Number.parseInt(__ENV.ACCOUNT_COUNT || '10000', 10);

if (!Number.isInteger(ACCOUNT_COUNT) || ACCOUNT_COUNT <= 0) {
  throw new Error('ACCOUNT_COUNT must be a positive integer');
}

const getRandomAccount = () => `acc_${Math.floor(Math.random() * ACCOUNT_COUNT)}`;

export function read_statement() {
  const res = http.get(`${READ_URL}/${getRandomAccount()}/statement`, {
    tags: { name: 'GET /accounts/:id/statement' },
  });
  check(res, { 'read status is 200': (r) => r.status === 200 });
  sleep(1);
}

export function write_transaction() {
  const payload = JSON.stringify({
    account_id: getRandomAccount(),
    amount: Math.floor(Math.random() * 50000) + 1000,
    operation: Math.random() > 0.5 ? 'CREDIT' : 'DEBIT',
    description: `Load test tx ${randomString(5)}`,
    metadata: { source: 'k6_load_test' }
  });
  const res = http.post(WRITE_URL, payload, {
    headers: { 'Content-Type': 'application/json' },
    tags: { name: 'POST /transactions' },
  });
  check(res, { 'write status is 201 or 200': (r) => r.status === 201 || r.status === 200 });
  sleep(1);
}
