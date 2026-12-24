import type { Connection } from '@tariboy/client'
import { createTasksClient } from '@tariboy/client/tasks'
import { createHttpClient } from '@tariboy/client/http'
import { createCoreClient } from '@tariboy/client/core'

export async function checkTypes(connection: Connection) {
  const { items } = createTasksClient(connection)
  const [queue] = await items.queues({}) ?? []
  const prefix: string = queue.prefix
  await items.create({ queue: prefix, title: 'Review', importance: 1n })
  // @ts-expect-error The API requires a title.
  await items.create({ queue: prefix })
  // @ts-expect-error Versions must remain lossless.
  await items.done({ key: 'DEV-1', version: 1 })
  await createHttpClient(connection).token.list({})
  await createCoreClient(connection).core.agent.list.watch({}, agents => agents?.length, console.error)
}
