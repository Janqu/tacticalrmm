"""Check local proxy routing without credentials or device operations."""
import urllib.error
import urllib.request


def main():
    for path, expected in [
        ("/api/", 200),
        ("/api/core/dashinfo/", 401),
        ("/api/v3/winupdates/", 401),
        ("/api/v3/superseded/", 401),
        ("/api/v3/1/routing-test/histresult/", 401),
        ("/api/v4/routing-test/1/chocoresult/", 401),
    ]:
        try:
            with urllib.request.urlopen("http://localhost:8088" + path, timeout=10) as response:
                status = response.status
        except urllib.error.HTTPError as error:
            status = error.code
        assert status == expected, f"{path}: expected {expected}, received {status}"
        print(f"{status} {path}")


if __name__ == "__main__":
    main()
