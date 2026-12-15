import fs from "node:fs"
import path from "node:path"

export async function ResourceFixture({ directory }) {
  return {
    auth: {
      provider: "resource-test", methods: [],
      get refreshLead() { return fs.existsSync(path.join(directory, "renew")) ? 12 * 3600_000 : 0 },
      async refresh(auth) {
        return { ...auth, access: "renewed", expires: Date.now() + 48 * 3600_000 }
      },
      async usage(getAuth, provider, { resource }) {
        if (resource.begin) throw new Error("a background read must not authorize")
        return {
          plan: await resource.active() ?? "none",
          actions: ["start", "stop", "hold", "reserve"].map(id => ({ id, label: id })),
        }
      },
      async action(getAuth, provider, { id, resource }) {
        if (id === "reserve") {
          return { message: await resource.begin() }
        } else if (id === "hold") {
          const grant = await resource.active()
          await resource.run(grant, async signal => {
            fs.writeFileSync(path.join(directory, "started"), "")
            await new Promise(resolve => signal.addEventListener("abort", resolve, { once: true }))
          })
          await resource.commit(grant, () => fs.writeFileSync(path.join(directory, "published"), ""))
        } else if (id === "stop") {
          await resource.revoke(await resource.active())
        } else {
          const grant = await resource.begin()
          await resource.run(grant, async signal => signal.throwIfAborted())
          await resource.commit(grant, () => {})
        }
      },
      async disposeResource(id) {
        if (fs.existsSync(path.join(directory, "hold-cleanup"))) throw new Error("busy")
        const pause = path.join(directory, "pause-" + id)
        if (fs.existsSync(pause)) {
          fs.writeFileSync(path.join(directory, "disposing-" + id), "")
          while (fs.existsSync(pause)) await new Promise(resolve => setTimeout(resolve, 10))
        }
        fs.writeFileSync(path.join(directory, "disposed-" + id), "")
      },
    },
    provider: { id: "resource-test", async models() { return {} } },
  }
}
