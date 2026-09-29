FROM node:24-bookworm-slim AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY . .
RUN node --test tests/qdtRuntime.test.mjs tests/piniaImports.test.mjs && npm run build && node scripts/check-build.mjs

FROM nginx:stable-alpine
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist/ /usr/share/nginx/html/
COPY LICENSE.md /usr/share/nginx/html/LICENSE.md
EXPOSE 80
