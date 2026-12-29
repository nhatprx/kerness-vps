# Only the browser and the test runner. run.sh mounts the tests and the programs, so this rarely has to be built again.
FROM node:24-slim
WORKDIR /work
COPY package*.json ./
RUN npm ci --no-audit --no-fund && npx playwright install --with-deps --only-shell chromium \
  && apt-get install -y -qq --no-install-recommends iproute2 && rm -rf /var/lib/apt/lists/*
# For the browsers that the tests start inside another network.
RUN ln -s /root/.cache/ms-playwright/chromium_headless_shell-*/chrome-headless-shell-linux*/chrome-headless-shell /usr/local/bin/browser
