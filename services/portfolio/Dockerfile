# The server side (server.py): no pytr, no browser, no Trade Republic session.
FROM python:3.15-slim
RUN pip install --no-cache-dir "mcp>=1.12,<2" "httpx>=0.27" "uvicorn>=0.30" tzdata
WORKDIR /app
COPY server.py quotes.py snapshot.py valuation.py notify.py rules.py store.py market.py analysis.py news.py \
     analyst.py analyst.md research.py ./
USER 10001:10001
CMD ["python", "server.py"]
