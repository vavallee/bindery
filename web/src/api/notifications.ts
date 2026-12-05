import { request } from './core'

export interface NotificationConfig {
  id: number
  name: string
  type: string
  url: string
  // topic, when set, makes Bindery POST to the URL's server root with a "topic"
  // field so ntfy renders the JSON natively instead of printing it (#1323).
  topic: string
  method: string
  headers: string
  onGrab: boolean
  onImport: boolean
  onUpgrade: boolean
  onFailure: boolean
  onHealth: boolean
  // onBookAnnounced fires when a refresh or scheduled discovery adds books to
  // an author already in the library (#2236). Off unless turned on.
  onBookAnnounced: boolean
  // Fires when a requester asks for a book or an author. Optional so an
  // older backend's response still type checks.
  onRequestCreated?: boolean
  enabled: boolean
}

// One row of the webhook delivery log (#4059). It never carries the target's
// URL or headers.
export interface NotificationDelivery {
  id: number
  notificationId: number
  notificationName: string
  eventType: string
  subject: string
  state: 'pending' | 'delivered' | 'failed'
  attempts: number
  // http_status, timeout, dns, connection, url_not_allowed, redirect, request,
  // expired, overflow, disabled, or empty on success.
  errorCode: string
  statusCode?: number
  nextAttemptAt?: string
  createdAt?: string
}

export const notificationsApi = {
  // Notifications
  listNotificationDeliveries: (problemsOnly = false) => request<NotificationDelivery[]>(`/notification/deliveries${problemsOnly ? '?problems=true' : ''}`),
  listNotifications: () => request<NotificationConfig[]>('/notification'),
  addNotification: (data: Partial<NotificationConfig>) => request<NotificationConfig>('/notification', { method: 'POST', body: JSON.stringify(data) }),
  updateNotification: (id: number, data: Partial<NotificationConfig>) => request<NotificationConfig>(`/notification/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
  deleteNotification: (id: number) => request<void>(`/notification/${id}`, { method: 'DELETE' }),
  testNotification: (id: number) => request<{ message: string }>(`/notification/${id}/test`, { method: 'POST' }),
}
