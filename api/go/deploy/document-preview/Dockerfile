FROM node:22-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends libreoffice-writer fonts-liberation fonts-crosextra-carlito fonts-crosextra-caladea fonts-dejavu-core && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY word.cjs worker.cjs /app/
USER 65534:33
ENV NODE_ENV=production
CMD ["node","/app/worker.cjs"]
