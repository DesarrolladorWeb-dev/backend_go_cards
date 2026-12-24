# LingoCards API (Go + PostgreSQL)

Backend MVP para LingoCards: cuentas, descarga de mazos y sincronización del
progreso de estudio. Está pensado para desplegarse en **Render** con una base
de datos **PostgreSQL en Neon**.

## Qué incluye

- Registro, login y logout con contraseñas cifradas con bcrypt y sesiones
  opacas (token aleatorio; en la base solo se guarda su hash SHA-256).
- Mazos y tarjetas públicas descargables como JSON.
- Progreso por usuario: `user_progress`, `review_logs` y
  `user_disabled_cards`.
- El JSON de `GET /api/v1/progress` es compatible con `ProgressBackup` de la
  app Flutter (incluye `app`, `version`, `exportedAt`, `progress` y `logs`).
- Migraciones SQL embebidas que se aplican automáticamente al arrancar.
- Contenido embebido (`internal/content/verbs.json`, 100 verbos) que se
  inserta/actualiza de forma idempotente al arrancar.
- Health check en `/health`, CORS configurable y apagado ordenado para Render.

## Estructura

```text
servidor_go/
  main.go                     arranque, migraciones, seed y servidor HTTP
  Dockerfile                  imagen multi-stage para Render
  render.yaml                 blueprint de Render
  internal/
    content/verbs.json        contenido inicial (mazos y tarjetas)
    content/content.go        carga idempotente del contenido
    database/database.go      pool pgx y runner de migraciones
    database/migrations/      migraciones SQL
    httpapi/                  rutas, auth, mazos, progreso y middlewares
```

## Variables de entorno

| Variable | Obligatoria | Descripción |
|---|---|---|
| `DATABASE_URL` | Sí | Cadena de conexión de Neon PostgreSQL (usa la cadena `-pooler`). |
| `PORT` | No | Puerto HTTP; Render lo asigna automáticamente. Local: `8080`. |
| `CORS_ORIGIN` | No | Origen permitido para CORS; por defecto `*`. |

> Nunca subas `DATABASE_URL` al repositorio. En Render se configura en la
> sección **Environment** del servicio.

## Correr en local

Requisitos: Go 1.19+ (el Dockerfile usa Go 1.22).

```powershell
$env:DATABASE_URL = 'postgresql://usuario:password@host-pooler.region.aws.neon.tech/neondb?sslmode=require&channel_binding=require'
$env:PORT = '8080'
go run .
```

Al arrancar se aplican las migraciones y se cargan los 100 verbos en Neon.
Comprueba con:

```powershell
Invoke-RestMethod http://localhost:8080/health
```

## Desplegar en Render

### Opción A: Blueprint (`render.yaml`)

1. Sube este repositorio (`servidor_go`) a GitHub (`backend_go_cards`).
2. En Render: **New → Blueprint** y selecciona el repositorio.
3. Render detecta `render.yaml`; cuando pida `DATABASE_URL`, pega la cadena
   de conexión de Neon.
4. Deploy. Render usará el `Dockerfile` y comprobará `/health`.

### Opción B: servicio manual

1. En Render: **New → Web Service** y conecta el repositorio.
2. Runtime: **Docker**; Dockerfile path: `./Dockerfile`.
3. Health check path: `/health`.
4. Environment: agrega `DATABASE_URL` con la cadena de Neon.
5. Deploy.

La región recomendada es **Ohio** (`us-east-2`), la misma de la base Neon
del ejemplo, para reducir la latencia. En el plan gratuito tanto Render como
Neon pueden “dormirse”; la primera petición puede tardar unos segundos.

## Endpoints

Base: `https://<tu-servicio>.onrender.com`

| Método | Ruta | Auth | Descripción |
|---|---|---|---|
| `GET` | `/` | No | Información básica del servicio. |
| `GET` | `/health` | No | Estado del servicio y de la base de datos. |
| `GET` | `/api/v1/decks` | No | Lista de mazos con sus tarjetas. `?cards=false` omite las tarjetas. |
| `GET` | `/api/v1/decks/{id}` | No | Detalle de un mazo con sus tarjetas. |
| `POST` | `/api/v1/auth/register` | No | Crea una cuenta y devuelve token. |
| `POST` | `/api/v1/auth/login` | No | Inicia sesión y devuelve token. |
| `GET` | `/api/v1/auth/me` | Sí | Datos del usuario autenticado. |
| `POST` | `/api/v1/auth/logout` | Sí | Invalida el token actual. |
| `GET` | `/api/v1/progress` | Sí | Descarga progreso, historial y tarjetas desactivadas. |
| `PUT` | `/api/v1/progress` | Sí | Reemplaza el estado de progreso del usuario. |
| `DELETE` | `/api/v1/progress` | Sí | Borra el progreso, historial y desactivadas del usuario. |

Las rutas protegidas usan `Authorization: Bearer <token>`. El token dura 30
días o hasta hacer logout.

### Ejemplos

```bash
API_URL="https://tu-servicio.onrender.com"

# Salud
curl "$API_URL/health"

# Descargar mazos
curl "$API_URL/api/v1/decks"

# Registro
curl -X POST "$API_URL/api/v1/auth/register" \
  -H "Content-Type: application/json" \
  -d '{"email":"demo@example.com","password":"Password123","name":"Demo"}'

# Subir progreso
curl -X PUT "$API_URL/api/v1/progress" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "progress": [{
      "cardId": "verb-abase",
      "ease": 2.5,
      "intervalDays": 3,
      "reps": 2,
      "lapses": 1,
      "lastQuality": 4,
      "due": "2026-12-24T10:00:00.000",
      "lastReviewed": "2026-12-21T09:30:00.000"
    }],
    "logs": [{
      "cardId": "verb-abase",
      "quality": 4,
      "reviewedAt": "2026-12-21T09:30:00.000",
      "intervalAfter": 3
    }],
    "disabledCardIds": []
  }'

# Descargar progreso
curl "$API_URL/api/v1/progress" -H "Authorization: Bearer $TOKEN"
```

`PUT /api/v1/progress` reemplaza por completo el progreso del usuario (útil
para sincronizar la copia de seguridad de la app). Las fechas aceptan
RFC 3339 o el formato local de Dart (`2026-12-24T10:00:00.000`); se guardan
en UTC. Las tarjetas desconocidas se rechazan con `400`.

## Pruebas

```bash
go test ./...
```

Para ejecutar la prueba de integración contra una base real (crea un usuario
temporal y lo elimina al terminar):

```powershell
$env:TEST_DATABASE_URL = 'postgresql://...'
go test ./internal/httpapi -run TestAPIIntegration -v -count=1
```

## Próximos pasos sugeridos

- Conectar la app Flutter a esta API (pantalla de cuenta y sincronización
  opcional, manteniendo SQLite como fuente offline).
- Servir imágenes/audio desde un CDN o desde el backend si se quiere dejar de
  incluir los assets en el APK.
- Sincronización incremental por tarjeta si varios dispositivos editan a la
  vez (el MVP usa reemplazo completo del progreso).
- Limpieza periódica de sesiones expiradas y recuperación de contraseña.
