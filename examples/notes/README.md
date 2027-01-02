# Notes: a sample app for your first shiplog preview

A tiny full-stack app: a page that lists and adds notes, a small API, and a
Postgres table. It uses Bun's built-in server and `Bun.SQL` only, so there is
nothing to install: it runs on shiplog's default toolchain image.

| Path | What |
|---|---|
| `api/server.ts` | `GET /ready`, `GET /api/notes` (newest 100), `POST /api/notes` with `{"text": "..."}` (1 to 500 characters, else 422). Reads `DATABASE_URL` and `PORT`. |
| `web/server.ts` | Serves `web/index.html` and forwards `/api/*` to `API_URL`. Reads `API_URL` and `PORT`. |
| `web/index.html` | The page. |
| `db/schema.sql`, `db/seed.sql` | The table and three made-up notes. |
| `.shiplog/preview.yml` | How shiplog runs it: two services and a Postgres 17 database. |

## Try a preview

1. Make a new GitHub repository of your own and copy the contents of this
   folder into its root, so the root holds `.shiplog/`, `api/`, `web/` and `db/`:

   ```sh
   cp -r examples/notes/. my-notes/
   cd my-notes && git init && git add . && git commit -m "notes sample"
   git remote add origin git@github.com:<you>/my-notes.git && git push -u origin main
   ```

2. Install your shiplog GitHub App on that repository.
3. In shiplog, add the repository to a project.
4. As a project owner or admin, approve its config (`.shiplog/preview.yml`) when
   shiplog shows it. Nothing runs before that, and a change needs approval again.
5. Start a task such as "add a delete button to each note". shiplog makes the
   database from `db/schema.sql` and `db/seed.sql`, starts both services and
   opens the preview at the `web` service.

## Run it on your own machine

With Bun and a Postgres you can reach:

```sh
psql "$DATABASE_URL" -f db/schema.sql -f db/seed.sql
(cd api && PORT=8080 bun server.ts) &
(cd web && API_URL=http://127.0.0.1:8080 PORT=3000 bun server.ts)
```

Then open <http://127.0.0.1:3000>.
