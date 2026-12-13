import http from 'k6/http';
import { check } from 'k6';
import exec from 'k6/execution';
import { Rate, Trend } from 'k6/metrics';

const profiles = {
  smoke: { rate: 5, duration: '10s', vus: 2 },
  endurance: { rate: 300, duration: '5m', vus: 16 },
  burst: { rate: 400, duration: '35s', vus: 16 },
};
const profileName = __ENV.TEST_PROFILE || 'smoke';
if (!Object.keys(profiles).includes(profileName)) {
  throw new Error(`Unknown TEST_PROFILE: ${profileName}. Use smoke, endurance or burst.`);
}
const profile = profiles[profileName];
const localHit = new Rate('status_local_hit');
const minuteLatencies = profileName === 'endurance'
  ? Array.from({ length: 5 }, (_, i) => new Trend(`minute_${i + 1}_latency`, true))
  : [];
const stagingURL = 'http://127.0.0.1:18767/api/status';

export const options = {
  scenarios: {
    status: {
      executor: 'constant-arrival-rate',
      rate: profile.rate,
      timeUnit: '1s',
      duration: profile.duration,
      preAllocatedVUs: profile.vus,
      maxVUs: profile.vus,
      gracefulStop: '2s',
    },
  },
  summaryTrendStats: ['med', 'p(95)', 'p(99)', 'max', 'count'],
  thresholds: {
    http_req_duration: [{ threshold: 'p(95)<50', abortOnFail: true, delayAbortEval: '5s' }],
    http_req_failed: [{ threshold: 'rate==0', abortOnFail: true, delayAbortEval: '5s' }],
    checks: [{ threshold: 'rate==1', abortOnFail: true, delayAbortEval: '5s' }],
    dropped_iterations: [{ threshold: 'count==0', abortOnFail: true, delayAbortEval: '5s' }],
  },
};

export default function () {
  const elapsed = exec.instance.currentTestRunDuration;
  const res = http.get(stagingURL, {
    headers: { 'X-Local-Query': '1' },
    redirects: 0,
    timeout: '1s',
  });
  check(res, {
    'HTTP 200 and fresh simulated devices': (r) => {
      if (r.status !== 200) return false;
      try {
        return r.json('summary.known_devices') > 0;
      } catch (_) {
        return false;
      }
    },
  });
  localHit.add(res.headers['X-Status-Cache'] === 'local-hit');
  if (minuteLatencies.length > 0) {
    const minute = Math.min(minuteLatencies.length - 1, Math.floor(elapsed / 60000));
    minuteLatencies[minute].add(res.timings.duration);
  }
}
