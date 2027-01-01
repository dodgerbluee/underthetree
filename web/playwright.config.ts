import { defineConfig, devices } from '@playwright/test';

// Another run on the same computer can take its own port.
const port = Number(process.env.BROWSER_TEST_PORT) || 8124;
const folder = './node_modules/.tmp/browser';

// Runs the real server with an empty database and the built pages: `npm run build` first.
export default defineConfig({
  testDir: './browser',
  outputDir: `${folder}/results`,
  workers: 1,
  reporter: process.env.CI ? 'github' : 'list',
  use: { ...devices['Desktop Chrome'], baseURL: `http://localhost:${port}`, trace: 'retain-on-failure', actionTimeout: 10_000, timezoneId: 'America/Chicago', contextOptions: { reducedMotion: 'reduce' } },
  projects: [
    { name: 'setup', testMatch: 'setup.spec.ts' },
    { name: 'phone', testMatch: 'journey.spec.ts', dependencies: ['setup'], use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
    { name: 'desktop', testMatch: 'journey.spec.ts', dependencies: ['setup'], use: { viewport: { width: 1280, height: 900 } } }
  ],
  webServer: {
    command: `rm -rf ${folder}/data && mkdir -p ${folder}/data && go build -C .. -o web/${folder}/christmas . && ${folder}/christmas`,
    url: `http://localhost:${port}/healthz`,
    timeout: 300_000,
    env: { ADDR: `127.0.0.1:${port}`, PUBLIC_URL: `http://localhost:${port}`, DATA_DIR: `${folder}/data`, WEB_DIR: 'dist/gift-tracker/browser' }
  }
});
