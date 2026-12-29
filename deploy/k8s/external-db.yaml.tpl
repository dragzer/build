# Selector-less Services backed by manual Endpoints pointing at the node IP.
# PostgreSQL and Redis run on the host (compose stack), NOT inside the cluster,
# so the cluster can be rebuilt without touching data.
#
# __NODE_IP__ must be replaced with the node's private/internal IP, e.g.:
#   sed "s/__NODE_IP__/$(hostname -I | awk '{print $1}')/" deploy/k8s/external-db.yaml.tpl \
#     | kubectl apply -f -
# Do not apply this template directly.
apiVersion: v1
kind: Service
metadata:
  name: dragz-postgres
  namespace: dragz-prod
  labels:
    app.kubernetes.io/part-of: dragz
spec:
  ports:
    - name: postgres
      protocol: TCP
      port: 5432
      targetPort: 5432
---
apiVersion: v1
kind: Endpoints
metadata:
  name: dragz-postgres
  namespace: dragz-prod
subsets:
  - addresses:
      - ip: __NODE_IP__
    ports:
      - name: postgres
        protocol: TCP
        port: 5432
---
apiVersion: v1
kind: Service
metadata:
  name: dragz-redis
  namespace: dragz-prod
  labels:
    app.kubernetes.io/part-of: dragz
spec:
  ports:
    - name: redis
      protocol: TCP
      port: 6379
      targetPort: 6379
---
apiVersion: v1
kind: Endpoints
metadata:
  name: dragz-redis
  namespace: dragz-prod
subsets:
  - addresses:
      - ip: __NODE_IP__
    ports:
      - name: redis
        protocol: TCP
        port: 6379
