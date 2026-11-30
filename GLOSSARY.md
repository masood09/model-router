# model-router

An OpenAI-compatible proxy that puts several local inference servers behind
one endpoint and switches which one serves, based on the model each request
names.

## Language

### Routing

**Model**:
A name a client puts in a request's `model` field. It maps to one backend and
one variant; several models can share a variant.
_Avoid_: model alias, route

**Backend**:
An upstream inference server the router forwards requests to, together with
the driver that changes what it serves.
_Avoid_: server, engine, upstream (the upstream is only the backend's address)

**Variant**:
What a backend is serving at a given time, such as one loaded model
configuration. Switching variants is what makes a request wait.
_Avoid_: model (a model is the name a client uses), profile

**Group**:
A set of backends that share a resource, such as one GPU, so that only one of
them is active at a time.
_Avoid_: pool, resource group

### Backend state

**Ready**:
A backend is ready when its readiness probe passes for the variant it serves:
it can take requests.
_Avoid_: up, loaded, healthy

**Running state**:
Whether a backend's process is up or on its way up, which can be true while
the backend is not yet ready. It is one of **running**, **not running** or
**unknown**. Not running covers stopping, stopped and failed. Unknown means the
router cannot see the process.
_Avoid_: stopped (for not running), ok (for running or not running)

**Startup grace**:
How long a backend that is running but not ready is waited for before it is
restarted.
_Avoid_: startup timeout, warm-up

**Hold**:
A backend is held while its hold file exists: its hardware is lent to
something else, its requests are refused, and the router leaves its lifecycle
alone.
_Avoid_: lock, pause, park
