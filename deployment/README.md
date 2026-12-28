# Running Platrium

| Folder | What it is for |
|---|---|
| [`compose/`](compose) | One server: the engine, Conduit and Postgres, with Docker Compose. |
| [`helm/platrium/`](helm/platrium) | A cluster of engines and workers on Kubernetes, with databases that you have already. |
| [`docker/`](docker) | How the images are built. |

## The images

`platrium/engine`, `platrium/worker` and `platrium/conduit`. A standalone engine has the worker in it, so only a cluster needs the second one. They run without root and have no shell. All settings are environment variables, which `docker run platrium/engine --help` lists.

The workflow [`release.yml`](../.github/workflows/release.yml) publishes the Enterprise Edition on Docker Hub, for amd64 and arm64:

| Tag | What it is |
|---|---|
| `1.2.3` | A version |
| `latest` | The newest version, without betas |
| `edge` | The last build that was started by hand |
| `83621ab` | The same, by its commit |

`PLATRIUM_VERSION` in `.env` and `image.tag` of the Helm chart choose one.

The Community Edition is not published, but anyone can build it. From the root of the repository:

```bash
for image in engine worker conduit; do
  docker build -f deployment/docker/Dockerfile --target $image -t platrium/$image .
done
```

No enterprise code is in these images. With `--build-arg EDITION=enterprise`, they are the Enterprise Edition.

## One server

```bash
cd deployment/compose
cp .env.example .env
```

Fill in `.env`, then:

```bash
docker compose up -d
```

The engine listens on port 3000 and Conduit on 3100, on this server only. Put a reverse proxy with HTTPS in front, and its address into `TRUSTED_PROXIES`. The address of Conduit belongs there too, so that the audit log says who asked it.

## Kubernetes

The cluster needs Postgres, MySQL or MariaDB, a Redis or Valkey, and a table in Amazon DynamoDB. The chart doesn't install any of them. Put what is secret into a Secret:

```bash
kubectl create secret generic platrium \
  --from-literal=PLATRIUM_SECRET_KEY="$(openssl rand -hex 32)" \
  --from-literal=DB_DSN='postgres://user:password@db.platrium.org/platrium' \
  --from-literal=REDIS_URL='rediss://redis.platrium.org:6379'
```

And the rest into a file, such as `my-values.yaml`:

```yaml
image:
  registry: registry.platrium.org
envFrom:
  - secretRef: {name: platrium}
env:
  APP_URL: https://files.platrium.org
  KV_DYNAMODB_TABLE: platrium
  KV_DYNAMODB_REGION: eu-central-1
trustedProxies: [10.0.0.0/8]
serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/platrium
engine:
  ingress:
    enabled: true
    host: files.platrium.org
```

```bash
helm install platrium deployment/helm/platrium -f my-values.yaml
```

[`values.yaml`](helm/platrium/values.yaml) explains every value.
