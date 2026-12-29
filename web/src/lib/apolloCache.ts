import { InMemoryCache } from "@apollo/client";
import { relayStylePagination } from "@apollo/client/utilities";

/** A cache that knows which lists come in pages. */
export const createCache = () =>
  new InMemoryCache({
    typePolicies: {
      Query: {
        fields: {
          // Pages of the admin user list accumulate under one key per filter set.
          adminUsers: relayStylePagination(["search", "sourceId", "status", "groupId"]),
          adminGroups: relayStylePagination(["search", "groupId"]),
          adminDrives: relayStylePagination(["search", "driveType"]),
          sharedWithMe: relayStylePagination(),
          recentFiles: relayStylePagination(),
          search: relayStylePagination(["text", "filter", "currentFolderId", "typing"]),
          folderContents: relayStylePagination(["folderId", "type", "sort"]),
          trash: relayStylePagination(["driveId"]),
        },
      },
    },
  });
