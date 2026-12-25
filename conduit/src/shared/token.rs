//! Finding the token of a request.

use axum::http::{HeaderMap, header};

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
}
