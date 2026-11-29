# Production image for the web app: a static Vite build served by an
# unprivileged nginx that also proxies /api and /ws to the gateway, so the
# browser sees a single origin exactly as it does behind the Vite dev
# server (see vite.config.ts). Used by the OpenShift deployment
# (deploy/openshift); docker compose development still runs `npm run dev`.

FROM node:22-alpine AS build
WORKDIR /app
# .npmrc carries legacy-peer-deps (see the comment in it).
COPY package.json package-lock.json .npmrc ./
RUN npm ci
COPY . .

# Both are baked into the bundle at build time, as Vite does with every
# VITE_ variable. The publishable key is public by design; leaving it empty
# only disables card deposits. VITE_AVATAR_ORIGIN feeds the production
# Content-Security-Policy (see vite.config.ts) and must be the origin the
# browser loads avatars from.
ARG VITE_STRIPE_PUBLISHABLE_KEY=
ARG VITE_AVATAR_ORIGIN=http://localhost:9000
ENV VITE_STRIPE_PUBLISHABLE_KEY=$VITE_STRIPE_PUBLISHABLE_KEY \
    VITE_AVATAR_ORIGIN=$VITE_AVATAR_ORIGIN
RUN npm run build

# nginx-unprivileged listens on 8080 and runs as a non-root user in group
# 0, so it also starts under the random UID OpenShift assigns.
FROM nginxinc/nginx-unprivileged:1.28-alpine
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 8080
