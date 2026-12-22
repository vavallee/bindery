import { request } from './core'

export type MediaServerType = 'jellyfin' | 'emby' | 'plex'

export interface MediaServer {
  id: string
  name: string
  type: MediaServerType
  baseUrl: string
  sectionId?: string
  enabled: boolean
  tokenConfigured: boolean
}

export interface MediaServerInput {
  id?: string
  name: string
  type: MediaServerType
  baseUrl: string
  token?: string
  sectionId?: string
  enabled: boolean
}

export interface MediaServerTestResult {
  ok: boolean
  message: string
}

export const mediaServersApi = {
  mediaServers: () => request<MediaServer[]>('/mediaservers'),
  saveMediaServers: (servers: MediaServerInput[]) =>
    request<MediaServer[]>('/mediaservers', { method: 'PUT', body: JSON.stringify(servers) }),
  testMediaServer: (server: Partial<MediaServerInput>) =>
    request<MediaServerTestResult>('/mediaservers/test', { method: 'POST', body: JSON.stringify(server) }),
}
