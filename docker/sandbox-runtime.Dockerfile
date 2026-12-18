# The computer each agent works in: Python with data, document and charting
# libraries, Node.js, a headless Chromium driven by Playwright (to run and
# look at the web pages and games agents build), CJK fonts, common
# command-line tools and security/CTF tools. No network at run time, so everything an agent may need
# is installed here.
FROM python:3.13-slim
ARG PIP_INDEX_URL=https://pypi.org/simple
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      fonts-noto-cjk jq ripgrep sqlite3 poppler-utils file unzip xz-utils bc less tree \
      nodejs libatomic1 \
 && rm -rf /var/lib/apt/lists/*
RUN pip install --no-cache-dir --index-url ${PIP_INDEX_URL} \
      numpy pandas scipy matplotlib \
      openpyxl xlrd python-docx pdfplumber pypdf \
      beautifulsoup4 lxml chardet tabulate playwright pillow
# Security and CTF tools (debuggers, binary and forensics tools, OCR, packet
# tools, pwntools, crypto and solver libraries); the same list goes on remote
# computers, see the script.
COPY docker/sandbox/ctf-tools.sh /usr/local/sbin/ctf-tools.sh
RUN sh /usr/local/sbin/ctf-tools.sh apt && PIP_INDEX_URL=${PIP_INDEX_URL} sh /usr/local/sbin/ctf-tools.sh pip \
 && sh /usr/local/sbin/ctf-tools.sh gem
# Chromium for Playwright, in a fixed place every user can read.
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/playwright
RUN playwright install --with-deps --only-shell chromium \
 && rm -rf /var/lib/apt/lists/* \
 && chmod -R a+rX /opt/playwright
COPY docker/sandbox/webshot /usr/local/bin/webshot
COPY docker/sandbox/matplotlibrc /etc/matplotlibrc
ENV MATPLOTLIBRC=/etc/matplotlibrc HOME=/tmp MPLCONFIGDIR=/tmp/matplotlib PYTHONDONTWRITEBYTECODE=1
RUN useradd --uid 1000 --create-home --home-dir /home/agent agent \
 && mkdir -p /workspace /nas && chown agent:agent /workspace /nas \
 && python -c "import matplotlib.font_manager as f; f._load_fontmanager(try_read_cache=False)" || true
USER agent
WORKDIR /workspace
CMD ["sleep", "infinity"]
