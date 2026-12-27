# Running Platrium

| Folder | What it is for |
|---|---|
| [`compose/`](compose) | One server: the engine, Conduit and Postgres, with Docker Compose. |
| [`helm/platrium/`](helm/platrium) | A cluster of engines and workers on Kubernetes, with databases that you have already. |
| [`docker/`](docker) | How the images are built. |

## The images

`platrium/engine`, `platrium/worker` and `platrium/conduit`. A standalone engine has the worker in it, so only a cluster needs the second one. They run without root and have no shell. All settings are environment variables, which `docker run platrium/engine --help` lists.

This builds them, from the root of the repository:

```bash
for image in engine worker conduit; do
  docker build -f deployment/docker/Dockerfile --target $image -t platrium/$image .
done
```

`--build-arg EDITION=enterprise` builds the Enterprise Edition. Without it, no enterprise code is in the images.

## One server

Only `compose.yaml` and `.env.example` from [`compose/`](compose) are needed. Copy the second one to `.env` and fill it in, then:

```bash
docker compose up -d
```

To build the images from the repository instead, run this in `deployment/compose`:

```bash
docker compose -f compose.yaml -f compose.build.yaml up -d --build
```

The engine listens on port 3000 and Conduit on 3100, on this server only. Put a reverse proxy with HTTPS in front, and its address into `TRUSTED_PROXIES`.

## Kubernetes

The cluster needs Postgres, MySQL or MariaDB, a Redis or Valkey, and a table in Amazon DynamoDB. The chart doesn't install any of them. Put what is secret into a Secret:

```bash
kubectl create secret generic platrium \
  --from-literal=PLATRIUM_SECRET_KEY="$(openssl rand -hex 32)" \
  --from-literal=DB_DSN='postgres://user:password@db.example.com/platrium' \
  --from-literal=REDIS_URL='rediss://redis.example.com:6379'
```

And the rest into a file, such as `my-values.yaml`:

```yaml
image:
  registry: registry.example.com
envFrom:
  - secretRef: {name: platrium}
env:
  APP_URL: https://files.example.com
  KV_DYNAMODB_TABLE: platrium
  KV_DYNAMODB_REGION: eu-central-1
trustedProxies: [10.0.0.0/8]
serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/platrium
engine:
  ingress:
    enabled: true
    host: files.example.com
```

```bash
helm install platrium deployment/helm/platrium -f my-values.yaml
```

[`values.yaml`](helm/platrium/values.yaml) explains every value.
