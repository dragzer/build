# Build context: assembled staging root. The SPA must already be built into
# frontend/admin/dist (targets/admin-web/build.sh) and nginx.admin.prod.conf
# copied into .build-assets/admin-web/ (dragzer-build assemble -build-dir).
FROM nginx:alpine
RUN rm -f /docker-entrypoint.d/10-listen-on-ipv6-by-default.sh
COPY frontend/admin/dist/ /usr/share/nginx/html/
COPY .build-assets/admin-web/nginx.admin.prod.conf /etc/nginx/conf.d/default.conf
