//! Reading and writing the headers that take more than a line.

use axum::http::{HeaderMap, HeaderValue, header};
use percent_encoding::{AsciiSet, NON_ALPHANUMERIC, utf8_percent_encode};

/// The token of a request, from `Authorization: Bearer` or from `?access_token=`. Only tokens for
/// one file are taken, so that nobody puts one that opens more into an address.
pub fn file_token(headers: &HeaderMap, query: Option<&str>) -> Option<String> {
    let token = match headers.get(header::AUTHORIZATION) {
        Some(value) => {
            let (scheme, token) = value.to_str().ok()?.split_once(' ')?;
            scheme.eq_ignore_ascii_case("bearer").then(|| token.trim())?
        }
        None => query?.split('&').find_map(|pair| pair.strip_prefix("access_token="))?,
    };
    let ok = |c: u8| c.is_ascii_alphanumeric() || c == b'-' || c == b'_';
    (token.starts_with("plf_") && token.bytes().all(ok)).then(|| token.to_string())
}

/// The entity tag of a version.
pub fn etag(version_id: &str) -> String {
    format!("\"{version_id}\"")
}

/// Whether an `If-None-Match` names this entity tag.
pub fn none_match(headers: &HeaderMap, etag: &str) -> bool {
    headers
        .get_all(header::IF_NONE_MATCH)
        .iter()
        .filter_map(|v| v.to_str().ok())
        .flat_map(|v| v.split(','))
        .any(|tag| tag.trim() == "*" || tag.trim().trim_start_matches("W/") == etag)
}

#[derive(Debug, PartialEq)]
pub enum Range {
    Whole,
    /// First and last byte.
    Part(u64, u64),
    Unsatisfiable,
}

/// Which bytes of a file a request is for. A header that is malformed or asks for several ranges
/// is ignored, which RFC 9110 allows, and so is one for a version that isn't current any more.
pub fn range(headers: &HeaderMap, size: u64, etag: &str) -> Range {
    if headers.get(header::IF_RANGE).is_some_and(|v| v.as_bytes() != etag.as_bytes()) {
        return Range::Whole;
    }
    let parsed = headers
        .get(header::RANGE)
        .and_then(|v| v.to_str().ok())
        .and_then(|v| v.split_once('='))
        .filter(|(unit, _)| unit.trim().eq_ignore_ascii_case("bytes"))
        .and_then(|(_, spec)| spec.trim().split_once('-'));
    // Some tools ask for a range of everything, and an empty file has none.
    let Some((first, last)) = parsed.filter(|_| size > 0) else { return Range::Whole };
    let number = |s: &str| if s.bytes().all(|b| b.is_ascii_digit()) { s.parse::<u64>().ok() } else { None };
    match (first, last) {
        ("", last) => match number(last) {
            None => Range::Whole,
            Some(0) => Range::Unsatisfiable,
            Some(n) => Range::Part(size.saturating_sub(n), size - 1),
        },
        (first, last) => match (number(first), number(last)) {
            (Some(first), None) if last.is_empty() && first < size => Range::Part(first, size - 1),
            (Some(first), None) if last.is_empty() && first >= size => Range::Unsatisfiable,
            (Some(first), Some(last)) if first <= last && first < size => Range::Part(first, last.min(size - 1)),
            (Some(first), Some(last)) if first <= last => Range::Unsatisfiable,
            _ => Range::Whole,
        },
    }
}

/// Makes a browser save the file under its name and never show it.
pub fn content_disposition(name: &str) -> HeaderValue {
    // What RFC 8187 allows as it is.
    const ENCODED: &AsciiSet = &NON_ALPHANUMERIC.remove(b'-').remove(b'.').remove(b'_').remove(b'~');
    let plain: String = name.chars().map(|c| if matches!(c, ' '..='~') && !matches!(c, '"' | '\\' | '%') { c } else { '_' }).collect();
    let value = format!("attachment; filename=\"{plain}\"; filename*=UTF-8''{}", utf8_percent_encode(name, ENCODED));
    HeaderValue::from_str(&value).unwrap_or(HeaderValue::from_static("attachment"))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn with(pairs: &[(header::HeaderName, &str)]) -> HeaderMap {
        pairs.iter().map(|(k, v)| (k.clone(), v.parse().unwrap())).collect()
    }

    #[test]
    fn only_tokens_for_one_file_are_taken() {
        let auth = |v: &str| file_token(&with(&[(header::AUTHORIZATION, v)]), None);
        assert_eq!(auth("Bearer plf_a-B_9").as_deref(), Some("plf_a-B_9"));
        assert_eq!(auth("bearer plf_a").as_deref(), Some("plf_a"));
        for wrong in ["Bearer plt_a", "plf_a", "Basic plf_a", "Bearer ", "Bearer plf_a b", "Bearer plf_a%20"] {
            assert_eq!(auth(wrong), None, "{wrong}");
        }
        let query = |q: &str| file_token(&HeaderMap::new(), Some(q));
        assert_eq!(query("a=b&access_token=plf_a").as_deref(), Some("plf_a"));
        assert_eq!((query("access_token=plt_a"), query("token=plf_a"), query("")), (None, None, None));
        // The header counts, even if it is wrong.
        assert_eq!(file_token(&with(&[(header::AUTHORIZATION, "Bearer plt_a")]), Some("access_token=plf_a")), None);
    }

    #[test]
    fn ranges() {
        let r = |v: &str| range(&with(&[(header::RANGE, v)]), 100, "\"v1\"");
        for (header, want) in [
            ("bytes=0-0", Range::Part(0, 0)),
            ("bytes=10-19", Range::Part(10, 19)),
            ("Bytes=10-", Range::Part(10, 99)),
            ("bytes=90-1000", Range::Part(90, 99)),
            ("bytes=-5", Range::Part(95, 99)),
            ("bytes=-500", Range::Part(0, 99)),
            ("bytes=100-", Range::Unsatisfiable),
            ("bytes=100-200", Range::Unsatisfiable),
            ("bytes=-0", Range::Unsatisfiable),
            ("bytes=5-4", Range::Whole),
            ("bytes=-", Range::Whole),
            ("bytes=a-b", Range::Whole),
            ("bytes=+1-5", Range::Whole),
            ("bytes=0-1,5-6", Range::Whole),
            ("bytes=99999999999999999999999-", Range::Whole),
            ("items=0-1", Range::Whole),
        ] {
            assert_eq!(r(header), want, "{header}");
        }
        assert_eq!(range(&HeaderMap::new(), 100, "\"v1\""), Range::Whole);
        assert_eq!(range(&with(&[(header::RANGE, "bytes=0-")]), 0, "\"v1\""), Range::Whole);
        let resumed = |tag: &str| range(&with(&[(header::RANGE, "bytes=5-"), (header::IF_RANGE, tag)]), 100, "\"v1\"");
        assert_eq!((resumed("\"v1\""), resumed("\"v2\"")), (Range::Part(5, 99), Range::Whole));
    }

    #[test]
    fn known_versions_are_recognized() {
        let known = |v: &str| none_match(&with(&[(header::IF_NONE_MATCH, v)]), "\"v1\"");
        assert!(known("\"v1\"") && known("W/\"v1\"") && known("\"v0\", \"v1\"") && known("*"));
        assert!(!known("\"v2\"") && !none_match(&HeaderMap::new(), "\"v1\""));
    }

    #[test]
    fn names_survive_and_cannot_add_headers() {
        let d = |name: &str| content_disposition(name).to_str().unwrap().to_string();
        assert_eq!(d("a b.txt"), "attachment; filename=\"a b.txt\"; filename*=UTF-8''a%20b.txt");
        assert_eq!(d("é\"\r\n;.txt"), "attachment; filename=\"____;.txt\"; filename*=UTF-8''%C3%A9%22%0D%0A%3B.txt");
    }
}
