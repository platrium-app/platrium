import { graphql } from "@/graphql"
import type { AdminDrivesQuery, StorageSettingsQuery } from "@/graphql/graphql"

export type AdminDriveNode = AdminDrivesQuery["adminDrives"]["edges"][number]["node"]
export type StorageSettings = StorageSettingsQuery["storageSettings"]

export const STORAGE_SETTINGS = graphql(`
  query StorageSettings {
    storageSettings {
      privateDriveQuota
      sharedDriveQuota
      countVersions
      totalUsed
      totalQuota
    }
  }
`)

export const ADMIN_DRIVES = graphql(`
  query AdminDrives($first: Int, $after: String, $search: String, $driveType: DriveType) {
    adminDrives(first: $first, after: $after, search: $search, driveType: $driveType) {
      totalCount
      pageInfo {
        hasNextPage
        endCursor
      }
      edges {
        cursor
        node {
          id
          name
          owner {
            id
            name
            email
          }
          limitKind
          metadata {
            driveType
            storageUsed
            versionsUsed
            storageQuota
            countsVersions
          }
        }
      }
    }
  }
`)

export const UPDATE_STORAGE_SETTINGS = graphql(`
  mutation UpdateStorageSettings($input: StorageSettingsInput!) {
    updateStorageSettings(input: $input) {
      totalUsed
    }
  }
`)

export const SET_DRIVE_LIMIT = graphql(`
  mutation SetDriveLimit($driveId: ID!, $kind: DriveLimitKind!, $bytes: Int64) {
    setDriveLimit(driveId: $driveId, kind: $kind, bytes: $bytes) {
      id
      limitKind
      metadata {
        driveType
        storageUsed
        versionsUsed
        storageQuota
        countsVersions
      }
    }
  }
`)

/** Whose drive it is, or its name if it belongs to nobody. */
export function driveTitle(drive: AdminDriveNode): string {
  return drive.owner?.name ?? drive.name
}
