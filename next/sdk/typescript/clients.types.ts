import type { Connection, RpcClient } from '@tariboy/client'
import { createTasksClient } from '@tariboy/tasks-client'
import { createHttpClient } from '@tariboy/http-client'
import { createCoreClient, version } from '@tariboy/core-client'
import { createEchoClient } from '@tariboy/echo-client'

declare const rpc: RpcClient
createCoreClient(rpc).core.thread.list({})
createTasksClient(rpc).items.queues({})
createEchoClient(rpc).messages.ping({})
// @ts-expect-error Only the host controls the connection.
rpc.close()
// @ts-expect-error HTTP and account operations require a host connection.
createHttpClient(rpc)

export async function checkTypes(connection: Connection) {
  const apiVersion: string = version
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
